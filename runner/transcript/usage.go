package transcript

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// What a directory's sessions used in tokens (issue 4da8d0ab,
// docs/superpowers/specs/2026-12-23-task-token-usage-design.md), read from the
// counts each agent writes to its own transcript. What one record means per
// store is in usage_stores.go; this file is the sum: which sessions, each
// request once, and reading on from an earlier answer.

// usageNow is the read time; a test pins it.
var usageNow = time.Now

// usageStore is a Store whose sessions record token counts.
type usageStore interface {
	Store
	// usageSessions lists the sessions in dir with the session each belongs to.
	usageSessions(dir string) ([]usageSession, error)
	// readUsage brings ss up to date with the store.
	readUsage(u *usageState, ss *usageSessionState, s usageSession) error
}

type usageSession struct {
	Session
	// root is the session that started this one as a subagent; "" for a
	// session of its own.
	root string
	m    match     // a lineStore's file
	dir  string    // opencode: the directory asked about
	at   time.Time // opencode: when the session was last written
}

// usageState is all a later read needs to go on from here (Usage.State).
type usageState struct {
	V        int                           `json:"v"`
	Sessions map[string]*usageSessionState `json:"s"`
	// Seen holds the 64-bit hash of every request counted, eight bytes each:
	// a fork's copy of a request is the same request.
	Seen []byte `json:"seen,omitempty"`

	seen map[uint64]bool
}

// usageStateVersion changes when what a state means does; a state of another
// version is dropped.
const usageStateVersion = 1

type usageSessionState struct {
	Rows  []transcriptproto.UsageRow `json:"rows,omitempty"`
	Root  string                     `json:"root,omitempty"`
	Files map[string]*usageFileState `json:"files,omitempty"`
	Cost  usageCost                  `json:"cost,omitzero"`
	// Next is agy's: the first generation to read next time.
	Next int64 `json:"next,omitempty"`
	// Updated and Children are opencode's (opencodeUsage).
	Updated  int64                    `json:"updated,omitempty"`
	Children map[string]*opencodeRead `json:"children,omitempty"`
	// Own counts the requests of the session's own file that were counted
	// here, Copied those another session had; CopyKey is the last of these. A
	// fork copies what its parent had, so they say whether the parent went on.
	Own     int    `json:"own,omitempty"`
	Copied  int    `json:"copied,omitempty"`
	CopyKey uint64 `json:"copy_key,omitempty"`
	// Bad counts the records that hold a usage this cannot read.
	Bad int `json:"bad,omitempty"`
}

// usageCost is what an agent reported about cost, as it reports it.
type usageCost struct {
	USD  float64 `json:"usd,omitempty"`
	Seen bool    `json:"seen,omitempty"`
	// claude's: a running total that starts at the total of Parent, the
	// session this one was forked from, and the output tokens it covers.
	Parent  string `json:"parent,omitempty"`
	Output  uint64 `json:"output,omitempty"`
	Unknown bool   `json:"unknown,omitempty"`
}

// usageFileState is how far one JSON-lines file was read, and what the
// reader of its next line has to know.
type usageFileState struct {
	Off int64 `json:"off"`
	// Head is the hash of the file's first HeadLen bytes: a file that no
	// longer begins so is another file.
	Head    uint64 `json:"head"`
	HeadLen int    `json:"head_len"`
	// The last request counted and where, for a store that writes one
	// request on several lines.
	LastKey uint64                      `json:"last_key,omitempty"`
	LastRow int                         `json:"last_row,omitempty"`
	Last    transcriptproto.UsageTokens `json:"last,omitzero"`
	// codex's (codexUsage).
	Model   string `json:"model,omitempty"`
	Total   uint64 `json:"total,omitempty"`
	StartNs int64  `json:"start_ns,omitempty"`
	Copying bool   `json:"copying,omitempty"`
}

// errUsageStale: a file the state covers is not the one it was read from.
var errUsageStale = errors.New("the transcript was replaced")

func newUsageState(raw json.RawMessage) *usageState {
	u := &usageState{}
	if len(raw) == 0 || json.Unmarshal(raw, u) != nil || u.V != usageStateVersion || len(u.Seen)%8 != 0 {
		u = &usageState{V: usageStateVersion}
	}
	if u.Sessions == nil {
		u.Sessions = map[string]*usageSessionState{}
	}
	u.seen = make(map[uint64]bool, len(u.Seen)/8)
	for b := u.Seen; len(b) > 0; b = b[8:] {
		u.seen[binary.LittleEndian.Uint64(b)] = true
	}
	return u
}

func usageHash(s string) uint64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, s)
	return h.Sum64()
}

// first reports whether key is a request not counted yet, and records it.
func (u *usageState) first(key uint64) bool {
	if u.seen[key] {
		return false
	}
	u.seen[key] = true
	u.Seen = binary.LittleEndian.AppendUint64(u.Seen, key)
	return true
}

// add counts one request's tokens and returns the row they went to.
func (ss *usageSessionState) add(model string, sub bool, t transcriptproto.UsageTokens) int {
	i := slices.IndexFunc(ss.Rows, func(r transcriptproto.UsageRow) bool { return r.Model == model && r.Subagent == sub })
	if i < 0 {
		i = len(ss.Rows)
		ss.Rows = append(ss.Rows, transcriptproto.UsageRow{Model: model, Subagent: sub})
	}
	ss.Rows[i].Add(t)
	return i
}

func usageKey(agent, id string) string { return agent + "/" + id }

// measureUsage answers one usage request: the sessions req selects, read on
// from req.State.
func measureUsage(stores []Store, failures []string, req transcriptproto.Request) transcriptproto.Response {
	for range 2 {
		u := newUsageState(req.State)
		resp, err := usageOnce(u, stores, slices.Clone(failures), req)
		if errors.Is(err, errUsageStale) {
			req.State = nil
			continue
		}
		if err != nil {
			return fail(transcriptproto.StatusStoreError, err.Error())
		}
		return resp
	}
	return fail(transcriptproto.StatusStoreError, errUsageStale.Error()+" while it was read")
}

func usageOnce(u *usageState, stores []Store, failures []string, req transcriptproto.Request) (transcriptproto.Response, error) {
	named := req.Session
	if named == "" && req.Newest {
		id, owner, fs, resp := newestSession(stores, failures, req.Dir)
		if owner == nil {
			return resp, nil
		}
		// Only its store is read below; ids are the agents' own.
		named, stores, failures = id, []Store{owner}, fs
	}

	type picked struct {
		st       Store
		s        usageSession
		reported bool // false: read only so that another's copies are known
	}
	var picks []picked
	answered := 0
	for _, st := range stores {
		us, ok := st.(usageStore)
		var ss []usageSession
		var err error
		if ok {
			ss, err = us.usageSessions(req.Dir)
		} else {
			var plain []Session
			plain, err = st.Sessions(req.Dir)
			for _, x := range plain {
				ss = append(ss, usageSession{Session: x})
			}
		}
		if err != nil {
			failures = append(failures, st.Agent()+": "+err.Error())
			continue
		}
		answered++
		if named == "" {
			for _, s := range ss {
				picks = append(picks, picked{st, s, true})
			}
			continue
		}
		if req.Session == "" { // the newest one may be a subagent's
			if i := slices.IndexFunc(ss, func(s usageSession) bool { return s.ID == named }); i >= 0 && ss[i].root != "" {
				named = usageTop(ss, named)
			}
		}
		if !slices.ContainsFunc(ss, func(s usageSession) bool { return s.ID == named }) {
			continue
		}
		from := usageAncestors(ss, named)
		for _, s := range ss {
			if s.ID == named || usageUnder(ss, s.ID, named) {
				picks = append(picks, picked{st, s, true})
			} else if from[s.ID] {
				picks = append(picks, picked{st, s, false})
			}
		}
		break
	}
	unavailable := ""
	if len(failures) > 0 {
		unavailable = "unavailable: " + strings.Join(failures, "; ")
	}
	// A state already holds sessions: their transcripts may be gone since.
	if len(picks) == 0 && len(u.Sessions) == 0 {
		switch {
		case answered == 0:
			return fail(transcriptproto.StatusStoreError, strings.Join(failures, "; ")), nil
		case named != "":
			return fail(transcriptproto.StatusNoSuchSession, strings.TrimSpace("no session "+named+" in this task's directory "+unavailable)), nil
		}
		return fail(transcriptproto.StatusNoSuchSession, strings.TrimSpace("no session in this task's directory "+unavailable)), nil
	}

	// A fork's file repeats its parent's requests, so the parent is read
	// first. The copy keeps the parent's times, hence the same Created.
	parents, depth := map[string]string{}, map[string]int{}
	for i := range picks {
		p := picks[i]
		if p.st.Agent() == "claude" && slices.ContainsFunc(picks, func(o picked) bool { return o.s.ID != p.s.ID && o.s.Created.Equal(p.s.Created) }) {
			parents[p.s.ID], _ = claudeDerived(p.s.m.path, p.s.ID)
		}
	}
	for id := range parents {
		for up := parents[id]; up != "" && depth[id] < len(parents); up = parents[up] {
			depth[id]++
		}
	}
	slices.SortStableFunc(picks, func(a, b picked) int {
		return cmp.Or(a.s.Created.Compare(b.s.Created), cmp.Compare(depth[a.s.ID], depth[b.s.ID]))
	})

	out := &transcriptproto.Usage{ReadNs: usageNow().UnixNano(), Sessions: []transcriptproto.UsageSession{}}
	var order []string
	reported := map[string]bool{}
	unsupported := map[string]bool{}
	for _, p := range picks {
		key := usageKey(p.st.Agent(), p.s.ID)
		us, ok := p.st.(usageStore)
		if !ok {
			order = append(order, key)
			unsupported[key], reported[key] = true, true
			continue
		}
		ss := u.Sessions[key]
		if ss == nil {
			ss = &usageSessionState{}
		}
		ss.Root = p.s.root
		err := us.readUsage(u, ss, p.s)
		if errors.Is(err, errUsageStale) {
			return transcriptproto.Response{}, err
		}
		if errors.Is(err, errNoUsageRecorded) {
			order = append(order, key)
			unsupported[key], reported[key] = p.reported, true
			continue
		}
		if err != nil {
			failures = append(failures, key+": "+err.Error())
			if len(ss.Rows) == 0 {
				continue // nothing was read of it: no session with 0 tokens
			}
		}
		if ss.Bad > 0 {
			failures = append(failures, fmt.Sprintf("%s: %d records hold a usage this transcript helper cannot read", key, ss.Bad))
		}
		u.Sessions[key] = ss
		// codex goes on with one session in a second file at times.
		if _, again := reported[key]; !again {
			order = append(order, key)
		}
		reported[key] = p.reported
	}
	// A session whose transcript is gone keeps what it had used.
	if named == "" {
		var gone []string
		for key := range u.Sessions {
			if _, ok := reported[key]; !ok {
				gone, reported[key] = append(gone, key), true
			}
		}
		slices.Sort(gone)
		order = append(gone, order...)
	}

	at := map[string]int{}
	for _, key := range order {
		agent, id, _ := strings.Cut(key, "/")
		if unsupported[key] {
			out.Sessions = append(out.Sessions, transcriptproto.UsageSession{Agent: agent, ID: id, Unsupported: true})
			continue
		}
		if ss := u.Sessions[key]; ss != nil && reported[key] && u.rootKey(key, reported) == key {
			row := transcriptproto.UsageSession{Agent: agent, ID: id, Rows: slices.Clone(ss.Rows)}
			row.CostMicroUSD, row.CostPartial = u.cost(agent, ss)
			at[key] = len(out.Sessions)
			out.Sessions = append(out.Sessions, row)
		}
	}
	for _, key := range order {
		ss := u.Sessions[key]
		if _, own := at[key]; own || ss == nil || !reported[key] {
			continue
		}
		i := at[u.rootKey(key, reported)]
		into := usageSessionState{Rows: out.Sessions[i].Rows}
		for _, r := range ss.Rows {
			into.add(r.Model, true, r.UsageTokens)
		}
		out.Sessions[i].Rows = into.Rows
	}
	if len(failures) > 0 {
		if len(out.Sessions) == 0 {
			return fail(transcriptproto.StatusStoreError, strings.Join(failures, "; ")), nil
		}
		out.Incomplete = true
		unavailable = "unavailable: " + strings.Join(failures, "; ")
	}
	state, err := json.Marshal(u)
	if err != nil {
		return transcriptproto.Response{}, err
	}
	out.State = state
	return transcriptproto.Response{Status: transcriptproto.StatusOK, Message: unavailable, Usage: out}, nil
}

// rootKey is the reported session key's use is told in: the top one of those
// that started it, itself when there is none or when they form a cycle.
func (u *usageState) rootKey(key string, reported map[string]bool) string {
	agent, _, _ := strings.Cut(key, "/")
	top := key
	for range len(u.Sessions) {
		ss := u.Sessions[top]
		if ss.Root == "" {
			return top
		}
		up := usageKey(agent, ss.Root)
		if u.Sessions[up] == nil || !reported[up] {
			return top
		}
		top = up
	}
	return key
}

// usageTop is the session at the top of those that started id, itself when
// they form a cycle.
func usageTop(ss []usageSession, id string) string {
	top := id
	for range ss {
		i := slices.IndexFunc(ss, func(s usageSession) bool { return s.ID == top })
		if i < 0 || ss[i].root == "" {
			return top
		}
		top = ss[i].root
	}
	return id
}

// usageUnder reports whether id was started by top, or by one that was.
func usageUnder(ss []usageSession, id, top string) bool {
	for range ss {
		i := slices.IndexFunc(ss, func(s usageSession) bool { return s.ID == id })
		if i < 0 || ss[i].root == "" {
			return false
		}
		if id = ss[i].root; id == top {
			return true
		}
	}
	return false
}

// usageAncestors is the claude sessions id was forked from, in ss: their
// requests are copied into id's file.
func usageAncestors(ss []usageSession, id string) map[string]bool {
	out := map[string]bool{}
	for id != "" {
		i := slices.IndexFunc(ss, func(s usageSession) bool { return s.ID == id })
		if i < 0 || ss[i].Agent != "claude" {
			break
		}
		if id, _ = claudeDerived(ss[i].m.path, id); out[id] {
			break // a cycle: not something claude writes
		}
		out[id] = true
	}
	return out
}

// cost is what ss's agent reported, in millionths of a dollar.
func (u *usageState) cost(agent string, ss *usageSessionState) (*int64, bool) {
	c := ss.Cost
	if !c.Seen {
		return nil, false
	}
	partial := c.Unknown
	if agent == "claude" {
		var counted uint64
		for _, r := range ss.Rows {
			counted += r.Output
		}
		if c.Parent != "" {
			p := u.Sessions[usageKey(agent, c.Parent)]
			if p == nil || !p.Cost.Seen || p.Cost.USD > c.USD {
				return nil, false // how much of the total is the parent's is not known
			}
			// Its total is subtracted as it is now. When it went on after the
			// fork, that is too much: what is left is part of the fork's.
			partial = partial || p.Own+p.Copied > ss.Copied
			c.USD -= p.Cost.USD
			c.Output -= min(c.Output, p.Cost.Output)
		}
		partial = partial || c.Output < counted
	}
	if !(c.USD >= 0 && c.USD < usageCostMax) {
		return nil, false // no cost, a NaN included
	}
	micro := int64(math.Round(c.USD * 1e6))
	return &micro, partial
}

// usageCostMax, in dollars, is past any session's cost.
const usageCostMax = 1e9

// usageHeadMax is how much of a file's beginning tells it from another.
const usageHeadMax = 1024

// readUsageLines hands visit every line of base/rel added since fs, and moves
// fs past them. A last line still being written is left for the next read: a
// JSON object cut short is not one. A line past jsonLineMax is skipped.
func readUsageLines(base, rel string, fs *usageFileState, visit func(line []byte)) error {
	f, fi, err := openRegular(base, rel)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	defer f.Close()
	head := make([]byte, usageHeadMax)
	n, err := f.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return err
	}
	head = head[:n]
	if fs.HeadLen > n || fs.Off > fi.Size() || fs.HeadLen > 0 && usageHash(string(head[:fs.HeadLen])) != fs.Head {
		return errUsageStale
	}
	if _, err := f.Seek(fs.Off, io.SeekStart); err != nil {
		return err
	}
	br := bufio.NewReaderSize(f, 64<<10)
	for err == nil || err == io.EOF {
		var line []byte
		size, skip := int64(0), false
		for {
			var chunk []byte
			chunk, err = br.ReadSlice('\n')
			size += int64(len(chunk))
			if !skip {
				line = append(line, chunk...)
				if len(line) > jsonLineMax {
					line, skip = nil, true
				}
			}
			if err != bufio.ErrBufferFull {
				break
			}
		}
		if err == io.EOF {
			if len(line) > 0 && json.Valid(line) {
				visit(line)
				fs.Off += size
			}
			break
		}
		if err != nil {
			return err
		}
		if line = bytes.TrimSpace(line); len(line) > 0 {
			visit(line)
		}
		fs.Off += size
	}
	fs.HeadLen = int(min(int64(len(head)), fs.Off))
	fs.Head = usageHash(string(head[:fs.HeadLen]))
	return nil
}

// usageSessions lists a line store's sessions; root is read off the header
// line where the store has subagent sessions of their own (codex).
func (s *usageLineStore) usageSessions(dir string) ([]usageSession, error) {
	ms, err := s.matches(dir)
	if err != nil {
		return nil, err
	}
	out := make([]usageSession, 0, len(ms))
	ids := map[string]bool{}
	for _, m := range ms {
		us := usageSession{Session: Session{Agent: s.agent, ID: m.h.id, Created: m.h.created}, m: m}
		if s.root != nil {
			us.root = s.root(m.path)
		}
		ids[us.ID] = true
		out = append(out, us)
	}
	for i := range out {
		if !ids[out[i].root] || out[i].root == out[i].ID {
			out[i].root = "" // nothing here to add it to
		}
	}
	return out, nil
}

// readUsage reads the session's main file, then its companions.
func (s *usageLineStore) readUsage(u *usageState, ss *usageSessionState, us usageSession) error {
	base, files := s.files(us.m)
	mainName := filepath.Base(us.m.path)
	names := []string{mainName}
	for _, f := range files {
		if f.Name != mainName && strings.HasSuffix(f.Name, ".jsonl") {
			names = append(names, f.Name)
		}
	}
	if ss.Files == nil {
		ss.Files = map[string]*usageFileState{}
	}
	for _, name := range names {
		fs := ss.Files[name]
		if fs == nil {
			fs = &usageFileState{}
			ss.Files[name] = fs
		}
		r := usageLines{u: u, ss: ss, fs: fs, id: us.ID, sub: name != mainName}
		if err := readUsageLines(base, name, fs, func(line []byte) { s.usage(&r, line) }); err != nil {
			return err
		}
	}
	return nil
}
