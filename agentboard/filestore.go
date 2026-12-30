package agentboard

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/on-keyday/agent-harness/datadir"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// FileStore is the Store under <data-dir>/board/: retention.json for the
// retention table, and one JSON Lines log per retained topic. Enums are
// stored as numbers and ids as hex, never as wire-encoded structs, so a
// later .bgn change cannot make an old log unreadable (the WAL's lesson).
type FileStore struct {
	dir string

	mu sync.Mutex
	// archMu serialises writes to archive files (create, purge). Archive
	// reads take no lock: every write replaces a file by rename, so an open
	// file is always a whole archive. Taken after mu, never before it.
	archMu sync.Mutex
	ret    map[string]Retention
	logs   map[string]*topicLog
	// purged holds the seqs Remove was asked for, so a late Append of one —
	// the publish's mirror racing the purge — is dropped instead of putting
	// the bytes back on disk. Process lifetime only: the race is in-process.
	purged map[string]map[uint64]bool

	openLog func(datadir.File) (logHandle, error) // a test puts a failing file here

	stop chan struct{}
	done chan struct{}
}

// topicLog is a topic's open log. buf holds whole records not yet written. Not
// a bufio.Writer: that keeps its first error for good.
type topicLog struct {
	f   logHandle
	buf []byte
}

type logHandle interface {
	io.WriteCloser
	Sync() error
}

const (
	storeVersion       = 1
	storeRetentionFile = "retention.json"
	// storeMaxLine bounds one record. A 1 MiB payload is ~1.4 MiB in base64;
	// the margin covers --agentboard-max-payload being raised.
	storeMaxLine = 64 << 20
	// storeFlushAt is how much a log buffers before it writes without waiting
	// for the next flush.
	storeFlushAt = 4 << 10
)

// storeFileName is the log's filename: a hash, because a topic name may hold
// characters a filesystem rejects. The name itself is in the log's header.
func storeFileName(topic string) string {
	sum := sha256.Sum256([]byte(topic))
	return hex.EncodeToString(sum[:16]) + ".log"
}

func (s *FileStore) logFile(topic string) datadir.File {
	return datadir.In(s.dir, storeFileName(topic))
}

// storeRecord is one line of a topic log. "hdr" opens the log; "msg" is a
// published message; "retract" withdraws one; "shown" moves a task's delivery
// mark; "member" records a task joining (on) or leaving the topic; "floor" is
// written by a purge rewrite and carries the highest seq and the last publish
// time the removed records held, so a purge lowers neither; "ring_floor" is
// written by a flush: no seq at or below it is loaded back into the ring.
// Fields not used by a type are omitted.
type storeRecord struct {
	T     string `json:"t"`
	V     int    `json:"v,omitempty"`
	Topic string `json:"topic,omitempty"`

	Seq              uint64 `json:"seq,omitempty"`
	InReplyTo        uint64 `json:"in_reply_to,omitempty"`
	Payload          []byte `json:"payload,omitempty"`
	FromRunner       string `json:"from_runner,omitempty"`
	FromTask         string `json:"from_task,omitempty"`
	FromHostname     string `json:"from_hostname,omitempty"`
	FromAgentProfile string `json:"from_agent_profile,omitempty"`
	SenderKind       uint8  `json:"sender_kind,omitempty"`
	FromName         string `json:"from_name,omitempty"`
	ReplyToTopic     string `json:"reply_to_topic,omitempty"`
	ReceivedAtMs     int64  `json:"received_at_ms,omitempty"`
	NoRetireOnReply  bool   `json:"no_retire_on_reply,omitempty"`
	NoContact        bool   `json:"no_contact,omitempty"`
	ExcludeSelf      bool   `json:"exclude_self,omitempty"`

	AtMs   int64  `json:"at_ms,omitempty"`
	By     uint8  `json:"by,omitempty"`
	ByTask string `json:"by_task,omitempty"`

	Task string `json:"task,omitempty"`
	On   bool   `json:"on,omitempty"`

	// An archive's header carries its id and message count (archive_store.go).
	Archive string `json:"archive,omitempty"`
	Count   int    `json:"count,omitempty"`
}

type retentionFile struct {
	Version int                        `json:"version"`
	Topics  map[string]retentionRecord `json:"topics"`
}

type retentionRecord struct {
	TTLMs   int64  `json:"ttl_ms,omitempty"`
	Forever bool   `json:"forever,omitempty"`
	SetBy   string `json:"set_by,omitempty"`
	SetAtMs int64  `json:"set_at_ms"`
}

// OpenFileStore opens (creating) dir. Records are buffered and written every
// flushEvery and on Close; flushEvery <= 0 flushes on Close only.
func OpenFileStore(dir string, flushEvery time.Duration) (*FileStore, error) {
	if err := datadir.Create(dir); err != nil {
		return nil, err
	}
	s := &FileStore{dir: dir, ret: map[string]Retention{}, logs: map[string]*topicLog{},
		purged: map[string]map[uint64]bool{}, stop: make(chan struct{}), done: make(chan struct{}),
		openLog: func(f datadir.File) (logHandle, error) {
			return f.OpenFile(os.O_CREATE | os.O_APPEND | os.O_WRONLY)
		}}
	raw, err := datadir.In(dir, storeRetentionFile).ReadFile()
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		var rf retentionFile
		if err := json.Unmarshal(raw, &rf); err != nil {
			return nil, fmt.Errorf("agentboard store: %s: %w", storeRetentionFile, err)
		}
		for name, r := range rf.Topics {
			s.ret[name] = Retention{
				TTL: time.Duration(r.TTLMs) * time.Millisecond, Forever: r.Forever,
				SetBy: taskFromHex(r.SetBy), SetAt: time.UnixMilli(r.SetAtMs),
			}
		}
	}
	if flushEvery > 0 {
		go s.flushLoop(flushEvery)
	} else {
		close(s.done)
	}
	return s, nil
}

func (s *FileStore) flushLoop(every time.Duration) {
	defer close(s.done)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			s.mu.Lock()
			s.flushAllLocked()
			s.mu.Unlock()
		}
	}
}

func (s *FileStore) flushAllLocked() {
	for name := range s.logs {
		_ = s.flushLocked(name) // logged there
	}
}

// flushLocked writes what topic's log has buffered. A failed write costs the
// records in that buffer and no later one: it logs how many, and closes the log,
// so that the next logLocked opens it again and repairs its last line.
func (s *FileStore) flushLocked(topic string) error {
	l, ok := s.logs[topic]
	if !ok || len(l.buf) == 0 {
		return nil
	}
	n, err := l.f.Write(l.buf)
	if err == nil {
		l.buf = nil
		return nil
	}
	rest := l.buf[n:]
	lost := bytes.Count(rest, []byte{'\n'})
	if len(rest) > 0 && rest[0] == '\n' {
		lost-- // whole but for its newline, which the repair adds
	}
	slog.Error("agentboard store: write failed, records lost", "topic", topic, "lost", lost, "err", err)
	_ = l.f.Close()
	delete(s.logs, topic)
	return err
}

func (s *FileStore) writeRetentionLocked() error {
	rf := retentionFile{Version: storeVersion, Topics: map[string]retentionRecord{}}
	for name, r := range s.ret {
		rec := retentionRecord{Forever: r.Forever, SetAtMs: r.SetAt.UnixMilli()}
		if !r.Forever {
			rec.TTLMs = r.TTL.Milliseconds()
		}
		if r.SetBy != (protocol.TaskID{}) {
			rec.SetBy = hex.EncodeToString(r.SetBy.Id[:])
		}
		rf.Topics[name] = rec
	}
	raw, err := json.Marshal(rf)
	if err != nil {
		return err
	}
	return datadir.In(s.dir, storeRetentionFile).Write(raw)
}

func headerLine(topic string) []byte {
	raw, _ := json.Marshal(storeRecord{T: "hdr", V: storeVersion, Topic: topic})
	return append(raw, '\n')
}

// logLocked returns topic's open log, which ends in a complete line and starts
// with a header.
func (s *FileStore) logLocked(topic string) (*topicLog, error) {
	if l, ok := s.logs[topic]; ok {
		return l, nil
	}
	path := s.logFile(topic)
	f, err := s.openLog(path)
	if err != nil {
		return nil, err
	}
	if err := startLog(path, f, topic); err != nil {
		_ = f.Close()
		return nil, err
	}
	l := &topicLog{f: f}
	s.logs[topic] = l
	return l, nil
}

// startLog repairs the last line a crash or a failed write left in f, the log at
// path, and then writes the header if f is empty: the torn line may have been
// the header itself.
func startLog(path datadir.File, f io.Writer, topic string) error {
	if err := mendLog(path); err != nil {
		return err
	}
	st, err := path.Stat()
	if err != nil || st.Size() > 0 {
		return err
	}
	_, err = f.Write(headerLine(topic))
	return err
}

// mendLog makes a log end in a complete line. A torn record left there would
// fuse with the next one, or be copied by a rewrite as a line of its own, where
// no purge can reach its bytes.
func mendLog(path datadir.File) error {
	cut, err := path.MendJSONLines()
	if cut > 0 {
		slog.Warn("agentboard store: cut a torn record", "file", path.String(), "bytes", cut)
	}
	return err
}

func (s *FileStore) closeLogLocked(topic string) {
	_ = s.flushLocked(topic) // logged there
	if l, ok := s.logs[topic]; ok {
		_ = l.f.Close()
		delete(s.logs, topic)
	}
}

func (s *FileStore) appendLocked(topic string, rec storeRecord) error {
	if _, ok := s.ret[topic]; !ok {
		return nil
	}
	l, err := s.logLocked(topic)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	l.buf = append(append(l.buf, raw...), '\n')
	if len(l.buf) < storeFlushAt {
		return nil
	}
	return s.flushLocked(topic)
}

func (s *FileStore) SetRetention(topic string, r Retention) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ret[topic] = r
	if err := s.writeRetentionLocked(); err != nil {
		return err
	}
	_, err := s.logLocked(topic)
	return err
}

func (s *FileStore) Drop(topic string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLogLocked(topic)
	delete(s.ret, topic)
	delete(s.purged, topic)
	if err := s.logFile(topic).Remove(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.writeRetentionLocked()
}

func (s *FileStore) Truncate(topic string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLogLocked(topic)
	path := s.logFile(topic)
	meta, err := scanMeta(path, topic)
	if err != nil {
		return err
	}
	// The purge empties the topic now: its period counts from here.
	out := append(headerLine(topic), floorLine(meta.maxSeq, time.Now())...)
	for _, task := range meta.memberList() {
		out = append(out, memberLine(task, true)...)
	}
	return path.Write(out)
}

func (s *FileStore) Append(topic string, m RetainedMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.purged[topic][m.Seq] {
		return nil
	}
	return s.appendLocked(topic, msgRecord(m))
}

func (s *FileStore) Retract(topic string, m RetainedMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(topic, retractRecord(m))
}

func retractRecord(m RetainedMessage) storeRecord {
	rec := storeRecord{T: "retract", Seq: m.Seq, AtMs: m.RetractedAt.UnixMilli(), By: uint8(m.RetractedBy)}
	if m.RetractedByTask != (protocol.TaskID{}) {
		rec.ByTask = hex.EncodeToString(m.RetractedByTask.Id[:])
	}
	return rec
}

// FlushRing records that the ring was emptied through seq: Load leaves every
// seq at or below it on disk. What was buffered is written and synced first,
// so the messages the ring no longer holds are on disk when this returns.
func (s *FileStore) FlushRing(topic string, through uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ret[topic]; !ok {
		// No log to keep the messages: answering ok would let the caller
		// empty the only copy.
		return ErrNotRetained
	}
	if err := s.syncLocked(topic); err != nil {
		return err
	}
	if err := s.appendLocked(topic, storeRecord{T: "ring_floor", Seq: through}); err != nil {
		return err
	}
	return s.syncLocked(topic)
}

func (s *FileStore) syncLocked(topic string) error {
	l, err := s.logLocked(topic)
	if err != nil {
		return err
	}
	if err := s.flushLocked(topic); err != nil {
		return err
	}
	return l.f.Sync()
}

// WriteMissing writes what of held a failed write kept out of topic's log: a
// message, or the withdrawal of one.
func (s *FileStore) WriteMissing(topic string, held []RetainedMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.flushLocked(topic); err != nil {
		return err
	}
	meta, err := scanMeta(s.logFile(topic), topic)
	if err != nil {
		return err
	}
	for _, m := range held {
		if s.purged[topic][m.Seq] {
			continue
		}
		if !meta.msgs[m.Seq] {
			if err := s.appendLocked(topic, msgRecord(m)); err != nil {
				return err
			}
		}
		if _, ok := meta.retracts[m.Seq]; !ok && !m.RetractedAt.IsZero() {
			if err := s.appendLocked(topic, retractRecord(m)); err != nil {
				return err
			}
		}
	}
	return s.flushLocked(topic)
}

// Tail returns the newest ringN live and ringN withdrawn messages of topic's
// log, ascending, ignoring any ring floor: what the ring held before a flush.
func (s *FileStore) Tail(topic string, ringN int) (live, withdrawn []RetainedMessage, err error) {
	path, err := s.flushed(topic)
	if err != nil {
		return nil, nil, err
	}
	meta, err := scanMeta(path, topic)
	if err != nil {
		return nil, nil, err
	}
	msgs, err := fetchMessages(path, topic, tailSeqs(meta, ringN, 0), meta)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
	for _, m := range msgs {
		if m.RetractedAt.IsZero() {
			live = append(live, m)
		} else {
			withdrawn = append(withdrawn, m)
		}
	}
	return live, withdrawn, nil
}

// tailSeqs picks the newest ringN live and ringN withdrawn seqs above floor.
func tailSeqs(meta logMeta, ringN int, floor uint64) map[uint64]bool {
	var live, withdrawn []uint64
	for _, seq := range meta.seqs() {
		if seq <= floor {
			continue
		}
		if _, ok := meta.retracts[seq]; ok {
			withdrawn = append(withdrawn, seq)
		} else {
			live = append(live, seq)
		}
	}
	want := map[uint64]bool{}
	for _, seqs := range [][]uint64{live, withdrawn} {
		sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
		if len(seqs) > ringN {
			seqs = seqs[len(seqs)-ringN:]
		}
		for _, seq := range seqs {
			want[seq] = true
		}
	}
	return want
}

func (s *FileStore) SetShown(topic string, task protocol.TaskID, seq uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(topic, storeRecord{T: "shown", Task: hex.EncodeToString(task.Id[:]), Seq: seq})
}

func (s *FileStore) SetMember(topic string, task protocol.TaskID, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(topic, storeRecord{T: "member", Task: hex.EncodeToString(task.Id[:]), On: on})
}

func memberLine(task protocol.TaskID, on bool) []byte {
	raw, _ := json.Marshal(storeRecord{T: "member", Task: hex.EncodeToString(task.Id[:]), On: on})
	return append(raw, '\n')
}

func (s *FileStore) Remove(topic string, seq uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.purged[topic] == nil {
		s.purged[topic] = map[uint64]bool{}
	}
	s.purged[topic][seq] = true
	s.closeLogLocked(topic)
	path := s.logFile(topic)
	if err := mendLog(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	meta, err := scanMeta(path, topic)
	if err != nil || !meta.msgs[seq] {
		return false, err
	}
	// Streamed into the replacement line by line: a log may hold far more
	// than the server can hold in memory.
	err = path.Rewrite(func(w io.Writer) error {
		f, err := path.Open()
		if err != nil {
			return err
		}
		defer f.Close()
		var werr error
		if err := eachLine(f, func(line []byte) {
			var rec metaRecord
			if json.Unmarshal(line, &rec) == nil && rec.Seq == seq && (rec.T == "msg" || rec.T == "retract") {
				return
			}
			if werr == nil {
				_, werr = w.Write(append(line, '\n'))
			}
		}); err != nil {
			return err
		}
		if werr != nil {
			return werr
		}
		// The removed record may have been the newest: keep the floor it set.
		_, err = w.Write(floorLine(meta.maxSeq, meta.lastAt))
		return err
	})
	return err == nil, err
}

func (s *FileStore) Page(topic string, beforeSeq uint64, limit int) ([]RetainedMessage, error) {
	path, err := s.flushed(topic)
	if err != nil {
		return nil, err
	}
	return pageFile(path, topic, beforeSeq, limit)
}

// pageFile is Page over one log file, a topic's or an archive's.
func pageFile(path datadir.File, topic string, beforeSeq uint64, limit int) ([]RetainedMessage, error) {
	meta, err := scanMeta(path, topic)
	if err != nil {
		return nil, err
	}
	seqs := meta.seqs()
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] > seqs[j] })
	want := map[uint64]bool{}
	for _, seq := range seqs {
		if beforeSeq != 0 && seq >= beforeSeq {
			continue
		}
		if len(want) == limit {
			break
		}
		want[seq] = true
	}
	msgs, err := fetchMessages(path, topic, want, meta)
	if err != nil {
		return nil, err
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq > msgs[j].Seq })
	return msgs, nil
}

func (s *FileStore) Bytes(topic string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var buffered int64
	if l, ok := s.logs[topic]; ok {
		buffered = int64(len(l.buf))
	}
	st, err := s.logFile(topic).Stat()
	if err != nil {
		return buffered
	}
	return st.Size() + buffered
}

func (s *FileStore) Load(ringN int) ([]StoredTopic, error) {
	s.mu.Lock()
	names := make([]string, 0, len(s.ret))
	for name := range s.ret {
		names = append(names, name)
	}
	s.mu.Unlock()
	sort.Strings(names)
	s.sweepOrphans(names)
	out := make([]StoredTopic, 0, len(names))
	for _, name := range names {
		path, err := s.flushed(name)
		if err != nil {
			return nil, err
		}
		meta, err := scanMeta(path, name)
		if err != nil {
			return nil, err
		}
		// Payloads only for what the ring will hold: the log itself can be
		// far larger than the server's memory. A flush keeps its messages
		// out of the ring across the restart.
		msgs, err := fetchMessages(path, name, tailSeqs(meta, ringN, meta.ringFloor), meta)
		if err != nil {
			return nil, err
		}
		sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
		st := StoredTopic{Name: name, Shown: meta.shown, Members: meta.memberList(), MaxSeq: meta.maxSeq, LastPublishedAt: meta.lastAt, RingFloor: meta.ringFloor}
		for _, m := range msgs {
			if m.RetractedAt.IsZero() {
				st.Ring = append(st.Ring, m)
			} else {
				st.Retracted = append(st.Retracted, m)
			}
		}
		s.mu.Lock()
		st.Retention = s.ret[name]
		s.mu.Unlock()
		out = append(out, st)
	}
	return out, nil
}

// sweepOrphans deletes every log that belongs to no retained topic — left by
// a Drop that removed the retention but not the file, or by a version before
// writes were refused for unretained topics. retention.json is the authority
// on what is retained; a log it does not name holds bytes no purge can reach.
func (s *FileStore) sweepOrphans(names []string) {
	keep := map[string]bool{}
	for _, n := range names {
		keep[storeFileName(n)] = true
	}
	entries, err := datadir.In(s.dir, ".").ReadDir()
	if err != nil {
		slog.Error("agentboard store: list for orphan sweep", "err", err)
		return
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".log" || keep[e.Name()] {
			continue
		}
		slog.Warn("agentboard store: removing a log no retained topic owns", "file", e.Name())
		if err := datadir.In(s.dir, e.Name()).Remove(); err != nil {
			slog.Error("agentboard store: orphan sweep", "file", e.Name(), "err", err)
		}
	}
}

func (s *FileStore) Close() error {
	select {
	case <-s.stop:
	default:
		close(s.stop)
	}
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for name := range s.logs {
		errs = append(errs, s.flushLocked(name))
		if l, ok := s.logs[name]; ok {
			errs = append(errs, l.f.Close())
			delete(s.logs, name)
		}
	}
	return errors.Join(errs...)
}

// logMeta is a log's index: every record but the message bodies.
type logMeta struct {
	msgs     map[uint64]bool // seqs with a msg record
	retracts map[uint64]metaRecord
	shown    map[protocol.TaskID]uint64
	members  map[protocol.TaskID]bool // the last member record per task
	maxSeq   uint64
	lastAt   time.Time
	// ringFloor is the newest ring_floor record's seq, 0 when none.
	ringFloor uint64
	// hdr is the log's header record (an archive's carries its metadata).
	hdr metaRecord
}

// memberList is the tasks whose last member record joined, sorted so a
// rewrite is deterministic.
func (m logMeta) memberList() []protocol.TaskID {
	var out []protocol.TaskID
	for task, on := range m.members {
		if on {
			out = append(out, task)
		}
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].Id[:], out[j].Id[:]) < 0 })
	return out
}

// seqs is every message seq in the log, unordered.
func (m logMeta) seqs() []uint64 {
	out := make([]uint64, 0, len(m.msgs))
	for seq := range m.msgs {
		out = append(out, seq)
	}
	return out
}

// metaRecord is storeRecord without the payload. Decoding a line into it
// scans the body without allocating it, which is what keeps an index pass
// over a large log in bounded memory.
type metaRecord struct {
	T            string `json:"t"`
	Seq          uint64 `json:"seq"`
	ReceivedAtMs int64  `json:"received_at_ms"`
	AtMs         int64  `json:"at_ms"`
	By           uint8  `json:"by"`
	ByTask       string `json:"by_task"`
	Task         string `json:"task"`
	On           bool   `json:"on"`
	Topic        string `json:"topic"`
	Archive      string `json:"archive"`
	Count        int    `json:"count"`
}

// flushed writes topic's buffered records out and returns its log path.
func (s *FileStore) flushed(topic string) (datadir.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.flushLocked(topic); err != nil {
		return datadir.File{}, err
	}
	return s.logFile(topic), nil
}

// scanMeta indexes one topic log. A line that does not decode — a damaged
// record — is skipped with a warning; the rest of the log still loads. A
// missing file is an empty log.
func scanMeta(path datadir.File, topic string) (logMeta, error) {
	m := logMeta{msgs: map[uint64]bool{}, retracts: map[uint64]metaRecord{}, shown: map[protocol.TaskID]uint64{}, members: map[protocol.TaskID]bool{}}
	f, err := path.Open()
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	defer f.Close()
	lineNo := 0
	err = eachLine(f, func(line []byte) {
		lineNo++
		var rec metaRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			slog.Warn("agentboard store: skipping unreadable record", "topic", topic, "line", lineNo, "err", err)
			return
		}
		if rec.Seq > m.maxSeq {
			m.maxSeq = rec.Seq
		}
		switch rec.T {
		case "msg":
			m.msgs[rec.Seq] = true
			if at := time.UnixMilli(rec.ReceivedAtMs); at.After(m.lastAt) {
				m.lastAt = at
			}
		case "retract":
			m.retracts[rec.Seq] = rec
		case "shown":
			m.shown[taskFromHex(rec.Task)] = rec.Seq
		case "member":
			m.members[taskFromHex(rec.Task)] = rec.On
		case "floor":
			if at := time.UnixMilli(rec.AtMs); at.After(m.lastAt) {
				m.lastAt = at
			}
		case "ring_floor":
			// The highest, not the last: a floor never moves down.
			if rec.Seq > m.ringFloor {
				m.ringFloor = rec.Seq
			}
		case "hdr":
			m.hdr = rec
		}
	})
	return m, err
}

// fetchMessages decodes the msg records whose seq is in want, with their
// withdrawal from meta applied. Only those bodies are allocated.
func fetchMessages(path datadir.File, topic string, want map[uint64]bool, meta logMeta) ([]RetainedMessage, error) {
	out := make([]RetainedMessage, 0, len(want))
	if len(want) == 0 {
		return out, nil
	}
	f, err := path.Open()
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	err = eachLine(f, func(line []byte) {
		var head metaRecord
		if json.Unmarshal(line, &head) != nil || head.T != "msg" || !want[head.Seq] {
			return
		}
		var rec storeRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		m := rec.message(topic)
		if r, ok := meta.retracts[m.Seq]; ok {
			m.RetractedAt = time.UnixMilli(r.AtMs)
			m.RetractedBy = protocol.RetractedBy(r.By)
			m.RetractedByTask = taskFromHex(r.ByTask)
		}
		out = append(out, m)
	})
	return out, err
}

func floorLine(maxSeq uint64, lastAt time.Time) []byte {
	rec := storeRecord{T: "floor", Seq: maxSeq}
	if !lastAt.IsZero() {
		rec.AtMs = lastAt.UnixMilli()
	}
	raw, _ := json.Marshal(rec)
	return append(raw, '\n')
}

// eachLine calls fn for every newline-terminated line and for a final
// unterminated one. fn must not keep the slice: one buffer is reused across
// lines, so a pass over a large log holds one line at a time. A line over
// storeMaxLine is skipped with a warning without being buffered whole. Not a
// Scanner: a Scanner fails the whole read on one line over its token cap,
// which is how the WAL once lost its entire file.
func eachLine(r io.Reader, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	oversize := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !oversize {
			buf = append(buf, chunk...)
			if len(buf) > storeMaxLine {
				oversize, buf = true, buf[:0]
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if oversize {
			slog.Warn("agentboard store: skipping a record over the line limit", "limit", storeMaxLine)
		} else if line := bytes.TrimRight(buf, "\n"); len(line) > 0 {
			fn(line)
		}
		buf, oversize = buf[:0], false
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func msgRecord(m RetainedMessage) storeRecord {
	rec := storeRecord{
		T: "msg", Seq: m.Seq, InReplyTo: m.InReplyTo, Payload: m.Payload,
		FromHostname: m.FromHostname, FromAgentProfile: m.FromAgentProfile,
		SenderKind: uint8(m.SenderKind), FromName: m.FromName, ReplyToTopic: m.ReplyToTopic,
		ReceivedAtMs: m.ReceivedAt.UnixMilli(), NoRetireOnReply: m.NoRetireOnReply,
		NoContact: m.NoContact, ExcludeSelf: m.ExcludeSelf,
	}
	if m.FromRunner != (protocol.RunnerID{}) {
		rec.FromRunner = hex.EncodeToString(m.FromRunner.Id[:])
	}
	if m.FromTask != (protocol.TaskID{}) {
		rec.FromTask = hex.EncodeToString(m.FromTask.Id[:])
	}
	return rec
}

func (rec storeRecord) message(topic string) RetainedMessage {
	m := RetainedMessage{
		Seq: rec.Seq, InReplyTo: rec.InReplyTo, Topic: topic, Payload: rec.Payload,
		FromTask: taskFromHex(rec.FromTask), FromHostname: rec.FromHostname,
		FromAgentProfile: rec.FromAgentProfile, SenderKind: protocol.SenderKind(rec.SenderKind),
		FromName: rec.FromName, ReplyToTopic: rec.ReplyToTopic, ReceivedAt: time.UnixMilli(rec.ReceivedAtMs),
		NoRetireOnReply: rec.NoRetireOnReply, NoContact: rec.NoContact, ExcludeSelf: rec.ExcludeSelf,
	}
	if raw, err := hex.DecodeString(rec.FromRunner); err == nil && len(raw) == 16 {
		copy(m.FromRunner.Id[:], raw)
	}
	return m
}

func taskFromHex(s string) protocol.TaskID {
	var t protocol.TaskID
	if raw, err := hex.DecodeString(s); err == nil && len(raw) == 16 {
		copy(t.Id[:], raw)
	}
	return t
}
