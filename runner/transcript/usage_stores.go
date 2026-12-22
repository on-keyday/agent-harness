package transcript

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/on-keyday/agent-harness/runner/transcriptproto"
)

// Where each store keeps its token counts, and what they mean. Every rule
// here was read off real sessions on a runner host (2026-12-23); the counts
// behind each are in the design's "Measured" section.

// errNoUsageRecorded: this version of the agent kept no token counts.
var errNoUsageRecorded = errors.New("no token counts recorded")

// usageLineStore is a lineStore whose lines record token counts.
type usageLineStore struct {
	*lineStore
	// usage counts one line.
	usage func(r *usageLines, line []byte)
	// root names the session a main file belongs to when a subagent's
	// session is one of its own; nil when the store has none.
	root func(path string) string
}

// usageLines is what a line's reader adds to.
type usageLines struct {
	u   *usageState
	ss  *usageSessionState
	fs  *usageFileState
	id  string
	sub bool // a companion file: a subagent's
}

// count adds one request, unless id names one already counted. The lines of
// one request that follow each other are one: the largest counts stand.
func (r *usageLines) count(id, model string, sub bool, t transcriptproto.UsageTokens) {
	t.Requests = 1
	if id != "" {
		key := usageHash(id)
		if key == r.fs.LastKey {
			last := &r.fs.Last
			row := &r.ss.Rows[r.fs.LastRow]
			for _, f := range []struct {
				had, row *uint64
				now      uint64
			}{
				{&last.Input, &row.Input, t.Input}, {&last.Output, &row.Output, t.Output},
				{&last.CacheRead, &row.CacheRead, t.CacheRead}, {&last.CacheCreation, &row.CacheCreation, t.CacheCreation},
			} {
				if f.now > *f.had {
					*f.row += f.now - *f.had
					*f.had = f.now
				}
			}
			return
		}
		if !r.u.first(key) {
			if !r.sub && key != r.ss.CopyKey {
				r.ss.Copied, r.ss.CopyKey = r.ss.Copied+1, key
			}
			return
		}
		r.fs.LastKey, r.fs.Last = key, t
	}
	if !r.sub {
		r.ss.Own++
	}
	i := r.ss.add(model, sub, t)
	if id != "" {
		r.fs.LastRow = i
	}
}

// bad records err, met reading a record that holds a usage: what it used is
// missing. A line that is no JSON is no record.
func (r *usageLines) bad(err error, holds bool) {
	var syntax *json.SyntaxError
	if holds && !errors.As(err, &syntax) {
		r.ss.Bad++
	}
}

// --- claude -----------------------------------------------------------------

type claudeUsageLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Message     struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			Input         uint64 `json:"input_tokens"`
			Output        uint64 `json:"output_tokens"`
			CacheRead     uint64 `json:"cache_read_input_tokens"`
			CacheCreation uint64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	// derived-from
	Sessions []struct {
		ID  string `json:"id"`
		Via string `json:"via"`
	} `json:"sessions"`
	// cost-state
	TotalCostUSD        *float64 `json:"totalCostUSD"`
	HasUnknownModelCost bool     `json:"hasUnknownModelCost"`
	ModelUsage          map[string]struct {
		OutputTokens uint64 `json:"outputTokens"`
	} `json:"modelUsage"`
}

// forkedFrom is the session this derived-from record says the file's own
// requests and cost start from: the last of the chain that is not the file's
// own id, unless /clear came between, which starts both anew.
func (l *claudeUsageLine) forkedFrom(own string) string {
	from := ""
	for _, s := range l.Sessions {
		if s.ID == own || !localID(s.ID) {
			continue
		}
		if from = s.ID; s.Via == "clear" {
			from = ""
		}
	}
	return from
}

// claudeSynthetic is the model name on an entry claude wrote itself, with no
// request behind it.
const claudeSynthetic = "<synthetic>"

func claudeUsage(r *usageLines, line []byte) {
	if !bytes.Contains(line, []byte(`"usage"`)) && !bytes.Contains(line, []byte(`"cost-state"`)) && !bytes.Contains(line, []byte(`"derived-from"`)) {
		return
	}
	var l claudeUsageLine
	if err := json.Unmarshal(line, &l); err != nil {
		r.bad(err, l.Type == "assistant" && l.Message.Usage != nil)
		return
	}
	switch l.Type {
	case "assistant":
		use := l.Message.Usage
		if use == nil || l.Message.Model == claudeSynthetic {
			return
		}
		r.count(l.Message.ID, l.Message.Model, r.sub || l.IsSidechain, transcriptproto.UsageTokens{
			Input: use.Input, Output: use.Output, CacheRead: use.CacheRead, CacheCreation: use.CacheCreation})
	case "derived-from":
		if !r.sub {
			r.ss.Cost.Parent = l.forkedFrom(r.id)
		}
	case "cost-state":
		if r.sub || l.TotalCostUSD == nil {
			return
		}
		c := &r.ss.Cost
		c.Seen, c.USD, c.Unknown, c.Output = true, *l.TotalCostUSD, l.HasUnknownModelCost, 0
		for _, m := range l.ModelUsage {
			c.Output += m.OutputTokens
		}
	}
}

// claudeDerived is the session path's file was forked from, "" for none.
func claudeDerived(path, own string) (string, error) {
	from := ""
	err := readUsageLines(filepath.Dir(path), filepath.Base(path), &usageFileState{}, func(line []byte) {
		if !bytes.Contains(line, []byte(`"derived-from"`)) {
			return
		}
		var l claudeUsageLine
		if json.Unmarshal(line, &l) == nil && l.Type == "derived-from" {
			from = l.forkedFrom(own)
		}
	})
	return from, err
}

// --- codex ------------------------------------------------------------------

type codexTokens struct {
	Input      uint64 `json:"input_tokens"` // cached ones included
	Cached     uint64 `json:"cached_input_tokens"`
	CacheWrite uint64 `json:"cache_write_input_tokens"`
	Output     uint64 `json:"output_tokens"` // reasoning included
	Total      uint64 `json:"total_tokens"`
}

type codexUsageLine struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type       string `json:"type"`
		Model      string `json:"model"`
		ForkedFrom string `json:"forked_from_id"`
		Info       *struct {
			Total *codexTokens `json:"total_token_usage"`
			Last  *codexTokens `json:"last_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

// codexCopyWindow: a fork writes its parent's records again at its start, all
// stamped then (within 0.5 s of the first line in the four seen; the first of
// its own came 10 s after it).
const codexCopyWindow = 2 * time.Second

// codexUsage counts the token_count events: last_token_usage is one request,
// and an event whose running total did not move repeats the one before. The
// running total itself starts over within some sessions, so it is not the sum.
func codexUsage(r *usageLines, line []byte) {
	first := r.fs.Off == 0
	if !first && !bytes.Contains(line, []byte(`"token_count"`)) && !bytes.Contains(line, []byte(`"turn_context"`)) {
		return
	}
	var l codexUsageLine
	if err := json.Unmarshal(line, &l); err != nil {
		r.bad(err, l.Payload.Type == "token_count")
		return
	}
	if first && l.Type == "session_meta" {
		r.fs.StartNs, r.fs.Copying = l.Timestamp.UnixNano(), l.Payload.ForkedFrom != ""
	}
	if r.fs.Copying && l.Timestamp.UnixNano()-r.fs.StartNs > int64(codexCopyWindow) {
		r.fs.Copying = false
	}
	switch {
	case l.Type == "turn_context":
		r.fs.Model = l.Payload.Model
	case l.Type == "event_msg" && l.Payload.Type == "token_count" && l.Payload.Info != nil:
		total, last := l.Payload.Info.Total, l.Payload.Info.Last
		if total == nil || last == nil || total.Total == r.fs.Total {
			return
		}
		r.fs.Total = total.Total
		if r.fs.Copying {
			return
		}
		cached := min(last.Input, last.Cached)
		cached += min(last.Input-cached, last.CacheWrite)
		r.count("", r.fs.Model, r.sub, transcriptproto.UsageTokens{
			Input: last.Input - cached, Output: last.Output, CacheRead: last.Cached, CacheCreation: last.CacheWrite})
	}
}

// codexRoot is the session a subagent's rollout belongs to.
func codexRoot(path string) string {
	root := ""
	headerLines(path, 1, func(o map[string]json.RawMessage) bool {
		var p struct {
			SessionID string          `json:"session_id"`
			Source    json.RawMessage `json:"source"` // a string, or {"subagent": …}
		}
		if json.Unmarshal(o["payload"], &p) != nil {
			return true
		}
		var src struct {
			Subagent json.RawMessage `json:"subagent"`
		}
		if json.Unmarshal(p.Source, &src) == nil && len(src.Subagent) > 0 {
			root = p.SessionID
		}
		return true
	})
	return root
}

// --- pi ---------------------------------------------------------------------

func piUsage(r *usageLines, line []byte) {
	if !bytes.Contains(line, []byte(`"usage"`)) {
		return
	}
	var l struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Role  string `json:"role"`
			Model string `json:"model"`
			Usage *struct {
				Input      uint64 `json:"input"`
				Output     uint64 `json:"output"`
				CacheRead  uint64 `json:"cacheRead"`
				CacheWrite uint64 `json:"cacheWrite"`
				Cost       *struct {
					Total float64 `json:"total"`
				} `json:"cost"`
			} `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &l); err != nil {
		r.bad(err, l.Type == "message" && l.Message.Usage != nil)
		return
	}
	if l.Type != "message" || l.Message.Role != "assistant" || l.Message.Usage == nil {
		return
	}
	// An entry's id is eight hex digits, so its time goes with it. A fork's
	// copy keeps both.
	key, use := "", l.Message.Usage
	if l.ID != "" {
		key = l.ID + " " + l.Timestamp
		if r.u.seen[usageHash(key)] {
			return
		}
	}
	r.count(key, l.Message.Model, r.sub, transcriptproto.UsageTokens{
		Input: use.Input, Output: use.Output, CacheRead: use.CacheRead, CacheCreation: use.CacheWrite})
	if use.Cost != nil {
		r.ss.Cost.Seen = true
		r.ss.Cost.USD = min(r.ss.Cost.USD+use.Cost.Total, usageCostMax)
	}
}

// --- opencode ---------------------------------------------------------------

// opencodeUsageMax bounds an export read for its tokens: it is held whole.
const opencodeUsageMax = 128 << 20

// opencodeRead is what one export held.
type opencodeRead struct {
	Rows []transcriptproto.UsageRow `json:"rows,omitempty"`
	Cost usageCost                  `json:"cost,omitzero"`
	// Mentions is how often the parent's export named this child when it was
	// read: a child's end adds one, and the listing does not show children.
	Mentions int                      `json:"mentions,omitempty"`
	Children map[string]*opencodeRead `json:"children,omitempty"`
}

type opencodeUsageMessage struct {
	Type  string         `json:"type"`
	Role  string         `json:"role"`
	Time  opencodeTime   `json:"time"`
	Cost  *float64       `json:"cost"`
	Model opencodeModel  `json:"model"`
	Old   string         `json:"modelID"`
	Parts []opencodeCall `json:"content"`
	// Tokens: input leaves out what the cache held, output leaves out
	// reasoning.
	Tokens *struct {
		Input     uint64 `json:"input"`
		Output    uint64 `json:"output"`
		Reasoning uint64 `json:"reasoning"`
		Cache     struct {
			Read  uint64 `json:"read"`
			Write uint64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
}

type opencodeModel struct {
	ID string `json:"id"`
}

type opencodeCall struct {
	Type  string `json:"type"`
	State struct {
		Metadata struct {
			SessionID string `json:"sessionID"`
		} `json:"metadata"`
	} `json:"state"`
}

func (s *opencodeStore) usageSessions(dir string) ([]usageSession, error) {
	rows, err := s.list(dir)
	if err != nil {
		return nil, err
	}
	out := make([]usageSession, 0, len(rows))
	for _, r := range rows {
		out = append(out, usageSession{Session: Session{Agent: "opencode", ID: r.ID, Created: time.UnixMilli(r.Created)}, dir: dir, at: time.UnixMilli(r.Updated)})
	}
	return out, nil
}

// readUsage reads the session's export again when opencode says it changed.
func (s *opencodeStore) readUsage(_ *usageState, ss *usageSessionState, us usageSession) error {
	if at := us.at.UnixMilli(); at != ss.Updated {
		r, err := s.exportUsage(us.dir, us.ID, &opencodeRead{Children: ss.Children}, map[string]bool{us.ID: true})
		if r == nil {
			return err
		}
		ss.Children, ss.Cost, ss.Rows = r.Children, usageCost{}, nil
		r.into(ss, false)
		if err != nil {
			return err // a subagent's export; Updated stays, so it is read again
		}
		ss.Updated = at
	}
	return nil
}

// into adds what r and its children used to ss.
func (r *opencodeRead) into(ss *usageSessionState, sub bool) {
	for _, row := range r.Rows {
		ss.add(row.Model, sub, row.UsageTokens)
	}
	ss.Cost.Seen = ss.Cost.Seen || r.Cost.Seen
	ss.Cost.USD = min(ss.Cost.USD+r.Cost.USD, usageCostMax)
	for _, id := range slices.Sorted(maps.Keys(r.Children)) {
		r.Children[id].into(ss, true)
	}
}

// exportUsage reads session id's export, and those of the subagents it
// started; had is what an earlier read found. visiting guards a cycle. With
// an error, a non-nil answer lacks only the subagents that could not be read.
func (s *opencodeStore) exportUsage(dir, id string, had *opencodeRead, visiting map[string]bool) (*opencodeRead, error) {
	f, err := s.export(dir, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, opencodeUsageMax+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > opencodeUsageMax {
		return nil, fmt.Errorf("opencode session export %s: past %d MiB, not read for its tokens", id, opencodeUsageMax>>20)
	}
	var exp struct {
		Info struct {
			Fork json.RawMessage `json:"fork"`
			Time opencodeTime    `json:"time"`
		} `json:"info"`
		Messages []struct {
			opencodeUsageMessage
			// opencode 1.x: the message under info, its parts beside it.
			Info  *opencodeUsageMessage `json:"info"`
			Parts []opencodeCall        `json:"parts"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &exp); err != nil {
		return nil, fmt.Errorf("opencode session export %s: %v", id, err)
	}
	out := &opencodeRead{}
	var own usageSessionState
	mentions := map[string]int{}
	for _, m := range exp.Messages {
		msg, parts := m.opencodeUsageMessage, m.opencodeUsageMessage.Parts
		if m.Info != nil {
			msg, parts = *m.Info, m.Parts
		}
		// A fork's copies have new ids and the times of the originals.
		if len(exp.Info.Fork) > 0 && msg.Time.Created < exp.Info.Time.Created {
			continue
		}
		if (msg.Type == "assistant" || msg.Role == "assistant") && msg.Tokens != nil {
			t, model := msg.Tokens, msg.Model.ID
			if model == "" {
				model = msg.Old
			}
			own.add(model, false, transcriptproto.UsageTokens{Requests: 1,
				Input: t.Input, Output: t.Output + t.Reasoning, CacheRead: t.Cache.Read, CacheCreation: t.Cache.Write})
			if msg.Cost != nil {
				out.Cost.Seen = true
				out.Cost.USD = min(out.Cost.USD+*msg.Cost, usageCostMax)
			}
		}
		for _, p := range parts {
			child := p.State.Metadata.SessionID
			if !strings.HasPrefix(p.Type, "tool") || !localID(child) || strings.HasPrefix(child, "-") || visiting[child] {
				continue
			}
			visiting[child] = true
			mentions[child] = bytes.Count(raw, []byte(child))
		}
	}
	out.Rows = own.Rows
	raw, exp.Messages = nil, nil // not held while the subagents' are read
	var errs []error
	for _, child := range slices.Sorted(maps.Keys(mentions)) {
		c := had.Children[child]
		if c == nil || c.Mentions != mentions[child] {
			if c == nil {
				c = &opencodeRead{}
			}
			r, err := s.exportUsage(dir, child, c, visiting)
			if err != nil {
				errs = append(errs, err)
			} else {
				r.Mentions = mentions[child]
			}
			if r != nil {
				c = r
			}
		}
		if out.Children == nil {
			out.Children = map[string]*opencodeRead{}
		}
		out.Children[child] = c
	}
	return out, errors.Join(errs...)
}

// --- agy --------------------------------------------------------------------

// agyStepSummary is the step type of a request agy makes for itself.
const agyStepSummary = 23

// agyUsageBlobMax bounds one record read for its tokens.
const agyUsageBlobMax = 8 << 20

func (s *agyStore) usageSessions(dir string) ([]usageSession, error) {
	rows, err := s.rows(dir)
	if err != nil {
		return nil, err
	}
	here := map[string]bool{}
	for _, r := range rows {
		here[r.ID] = true
	}
	// The index has no creation time; the last write orders them.
	updated := map[string]time.Time{}
	if ss, err := s.Sessions(dir); err == nil {
		for _, x := range ss {
			updated[x.ID] = x.Updated
		}
	}
	out := make([]usageSession, 0, len(rows))
	for _, r := range rows {
		us := usageSession{Session: Session{Agent: "agy", ID: r.ID, Created: updated[r.ID]}}
		if here[r.Parent] && r.Parent != r.ID {
			us.root = r.Parent
		}
		out = append(out, us)
	}
	return out, nil
}

// readUsage reads the conversation's generations (gen_metadata), one per
// model request:
//
//	1.4   usage: 2 input not from the cache, 3 output (thinking included),
//	      5 read from the cache, 11 the response's id
//	1.19  the model
//
// A step of type agyStepSummary is a request of its own (a title, or the
// summary a long conversation is cut down to) with no generation: its usage
// is the same message at 5.9 of the step, and its model is only a number, so
// it is counted under no name.
//
// No count of what was written to the cache was seen, so CacheCreation stays 0.
func (s *agyStore) readUsage(u *usageState, ss *usageSessionState, us usageSession) error {
	rel := "conversations/" + us.ID + ".db"
	if _, ok := lstatRegular(s.root, rel); !ok {
		if len(ss.Rows) > 0 {
			return nil // deleted since: what it had used stands
		}
		return errors.New("the conversation's file is not there")
	}
	ctx, cancel := context.WithTimeout(context.Background(), agyIndexTimeout)
	defer cancel()
	cmd := agySQLite(ctx, filepath.Join(s.root, filepath.FromSlash(rel)),
		fmt.Sprintf("SELECT idx, CASE WHEN length(data) > %[1]d THEN 'large' ELSE hex(data) END FROM gen_metadata WHERE idx >= %[2]d ORDER BY idx; SELECT 'step', CASE WHEN length(step_payload) > %[1]d THEN 'large' ELSE hex(step_payload) END FROM steps WHERE step_type = %[3]d ORDER BY idx",
			agyUsageBlobMax, ss.Next, agyStepSummary),
		"-noheader", "-list")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("sqlite3 %s: %v", rel, err)
	}
	r := usageLines{u: u, ss: ss, fs: &usageFileState{}, id: us.ID}
	from := ss.Next
	whole := true // every generation so far has its usage
	gens, large, unread := 0, 0, 0
	lines := bufio.NewScanner(pipe)
	lines.Buffer(nil, 2*agyUsageBlobMax+64)
	var bad error
	for bad == nil && lines.Scan() {
		line := lines.Text()
		idx, hx, _ := strings.Cut(strings.TrimSpace(line), "|")
		if hx == "large" {
			large++
			continue
		}
		b, herr := hex.DecodeString(hx)
		if idx == "step" && herr == nil {
			if use := pbField(pbField(b, 5), 9); use != nil {
				id := string(pbField(use, 11))
				if id == "" {
					id = "agy " + us.ID + " " + hx
				}
				r.count(id, "", false, agyTokens(use))
			}
			continue
		}
		n, err := strconv.ParseInt(idx, 10, 64)
		if err != nil || herr != nil {
			bad = fmt.Errorf("sqlite3 %s: a gen_metadata row reads %.40q (agy's layout differs from what this transcript helper reads)", rel, line)
			break
		}
		gens++
		gen := pbField(b, 1)
		use := pbField(gen, 4)
		if use == nil {
			// Not written yet, or never: read again from here next time. The
			// ones after it are counted now and known by their ids then.
			whole = false
			unread++
			continue
		}
		if whole {
			from = n + 1
		}
		id := string(pbField(use, 11))
		if id == "" {
			id = fmt.Sprintf("agy %s %d", us.ID, n)
		}
		// All zero: the request failed.
		if t := agyTokens(use); t != (transcriptproto.UsageTokens{}) {
			r.count(id, string(pbField(gen, 19)), false, t)
		}
	}
	ss.Next = from
	if bad != nil || lines.Err() != nil {
		cancel() // stop sqlite3 rather than read the rest
		_ = cmd.Wait()
		return cmp.Or(bad, lines.Err())
	}
	if err := cmd.Wait(); err != nil {
		if strings.Contains(stderr.String(), "no such table") {
			return errNoUsageRecorded
		}
		return fmt.Errorf("sqlite3 %s: %v: %s", rel, err, strings.TrimSpace(stderr.String()))
	}
	switch {
	case large > 0:
		return fmt.Errorf("%s: %d records past %d MiB, not read for their tokens", rel, large, agyUsageBlobMax>>20)
	case gens > 1 && gens == unread && len(ss.Rows) == 0:
		// One without is a request still running; all without are not.
		return fmt.Errorf("%s: none of %d generations has a usage (agy's layout differs from what this transcript helper reads)", rel, gens)
	}
	return nil
}

func agyTokens(use []byte) transcriptproto.UsageTokens {
	num := func(f uint64) uint64 { v, _ := pbVarint(use, f); return v }
	return transcriptproto.UsageTokens{Input: num(2), Output: num(3), CacheRead: num(5)}
}
