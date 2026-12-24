package runner

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/runner/transcriptproto"
	"github.com/on-keyday/objtrsf/trsf"
)

func mustAgents(t *testing.T, s string) ProfileSet {
	t.Helper()
	ps, err := ParseAgentsFile([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestParseAgentsFile(t *testing.T) {
	ps := mustAgents(t, `{"generated":{"agents":"claude,codex","new_key":[1]},"agents":[
		{"bin":"/opt/claude.exe","agentArgs":["--model","x"],"oneshotArgv":["-p","{prompt}"],"resumeOneshotArgv":["-c","-p","{prompt}"]},
		{"name":"box","bin":"box.sh","isolated":true,"execEntry":["in"],"forwardEntry":["fwd"],"transcriptStore":"codex",
		 "streamAdapter":"ad","streamOnly":true,"interactivePrompt":"argv","interactiveArgv":["{args}"],"resumeInteractiveArgv":["{args}"]}]}`)
	if got := ps.Names(); !slices.Equal(got, []string{"claude", "box"}) {
		t.Fatalf("names %v, want the default named after its bin", got)
	}
	d, _ := ps.Resolve("")
	box, _ := ps.Resolve("box")
	if d.Bin != "/opt/claude.exe" || len(d.AgentArgs) != 2 || d.Isolated {
		t.Fatalf("default %+v", d)
	}
	if !box.Isolated || !box.StreamOnly || box.StreamAdapter != "ad" || box.TranscriptStore != "codex" ||
		len(box.ExecEntry) != 1 || len(box.ForwardEntry) != 1 || len(box.InteractiveArgv) != 1 {
		t.Fatalf("box %+v", box)
	}
}

func TestParseAgentsFileRefuses(t *testing.T) {
	ok := `{"agents":[{"bin":"a"}]}`
	mustAgents(t, ok)
	long := strings.Repeat("n", 200)
	for in, want := range map[string]string{
		``:                        "agents file",
		ok + ok:                   "more than one",
		`{}`:                      "at least one",
		`{"agents":[]}`:           "at least one",
		`{"agents":[{}]}`:         `no "bin"`,
		`{"agent":[{"bin":"a"}]}`: "unknown field",
		`{"agents":[{"bin":"a","isolatd":true}]}`:               "unknown field",
		`{"agents":[{"bin":"a"},{"bin":"b"}]}`:                  `no "name"`,
		`{"agents":[{"bin":"a"},{"name":"a","bin":"b"}]}`:       "duplicate",
		`{"agents":[{"bin":"a","execEntry":["x"]}]}`:            "not isolated",
		`{"agents":[{"bin":"a","interactivePrompt":"x"}]}`:      "agent 0",
		`{"agents":[{"bin":"a","oneshotArgv":["{prompt}"]}]}`:   "resumeOneshotArgv",
		`{"agents":[{"bin":"a","interactiveArgv":["{args}"]}]}`: "resumeInteractiveArgv",
		`{"agents":[{"bin":"a","name":"` + long + long + `"}]}`: "at most 255",
		`{"agents":[{"bin":"a"},{"name":"1` + long + `","bin":"b"},{"name":"2` + long + `","bin":"b"},{"name":"3` + long + `","bin":"b"}]}`: "at most 512",
	} {
		if _, err := ParseAgentsFile([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.80s: err %v, want %q", in, err, want)
		}
	}
}

type agentsRig struct {
	file  *fakeFile
	sent  []protocol.RunnerAgents
	fail  error
	w     *AgentsWatcher
	clock time.Time
}

const (
	agentsA  = `{"agents":[{"bin":"/x/a"}]}`
	agentsAB = `{"agents":[{"bin":"/x/a"},{"name":"b","bin":"/x/b","agentArgs":["--isolated-state"]}]}`
	agentsBA = `{"agents":[{"name":"b","bin":"/x/b"},{"name":"a","bin":"/x/a"}]}`
)

func newAgentsRig(t *testing.T, initial string) *agentsRig {
	t.Helper()
	r := &agentsRig{clock: time.Unix(1000, 0)}
	r.file = &fakeFile{data: initial, mod: r.clock}
	r.w = NewAgentsWatcher("/cfg/agents.json", func(a protocol.RunnerAgents) error {
		if r.fail != nil {
			return r.fail
		}
		r.sent = append(r.sent, a)
		return nil
	}, nil)
	r.w.Stat = func(string) (os.FileInfo, error) {
		if r.file.missing {
			return nil, fs.ErrNotExist
		}
		return fakeInfo{size: int64(len(r.file.data)), mod: r.file.mod}, nil
	}
	r.w.Read = func(string) ([]byte, error) { return []byte(r.file.data), nil }
	if err := r.w.Load(); err != nil {
		t.Fatal(err)
	}
	return r
}

// edit writes the file and polls until it is read.
func (r *agentsRig) edit(data string) {
	r.clock = r.clock.Add(time.Second)
	r.file.data, r.file.mod, r.file.missing = data, r.clock, false
	r.w.Poll()
	r.w.Poll()
}

func agentNames(a protocol.RunnerAgents) string {
	var n []string
	for _, p := range a.AgentProfiles {
		n = append(n, string(p.Name))
	}
	return strings.Join(n, ",")
}

func errOf(a protocol.RunnerAgents) string {
	if e := a.Error(); a.ErrorPresent() && e != nil {
		return string(*e)
	}
	return ""
}

func TestAgentsWatcherApplies(t *testing.T) {
	r := newAgentsRig(t, agentsA)
	r.w.Poll()
	if len(r.sent) != 0 {
		t.Fatal("sent with no change")
	}
	checked := make(chan ProfileSet, 1)
	r.w.Check = func(ps ProfileSet) { checked <- ps }
	r.edit(agentsAB)
	if len(r.sent) != 1 || agentNames(r.sent[0]) != "a,b" || string(r.sent[0].AgentBin) != "a" ||
		!r.sent[0].IsolatedState() || errOf(r.sent[0]) != "" {
		t.Fatalf("sent %+v", r.sent)
	}
	if ps := <-checked; len(ps.Names()) != 2 {
		t.Fatalf("checked %v", ps.Names())
	}
	r.edit(agentsBA) // another default
	if d, _ := r.w.State.Load().Resolve(""); d.Name != "b" || string(r.sent[1].AgentBin) != "b" || r.sent[1].IsolatedState() {
		t.Fatalf("default %q, sent %+v", d.Name, r.sent[1])
	}
}

func TestAgentsWatcherBadFileKeepsAgents(t *testing.T) {
	r := newAgentsRig(t, agentsAB)
	for _, bad := range []string{`{"agents":[`, `{"agents":[{"bin":"/x/a"},{"name":"c","bin":"/x/c","typo":1}]}`} {
		n := len(r.sent)
		r.edit(bad)
		if got := r.w.State.Load().Names(); !slices.Equal(got, []string{"a", "b"}) {
			t.Fatalf("agents %v after a bad file", got)
		}
		if len(r.sent) != n+1 || agentNames(r.sent[n]) != "a,b" || errOf(r.sent[n]) == "" {
			t.Fatalf("sent %+v", r.sent[n:])
		}
	}
	n := len(r.sent)
	r.edit(`{"agents":[{"bin":"/x/a"},{"name":"c","bin":"/x/c","typo":1}]} `) // the same reason
	if len(r.sent) != n {
		t.Fatal("the same reason was sent again")
	}
	r.file.missing = true
	r.w.Poll()
	r.w.Poll()
	if len(r.sent) != n+1 || !strings.Contains(errOf(r.sent[n]), "/cfg/agents.json") {
		t.Fatalf("a missing file: %+v", r.sent[n:])
	}
	r.edit(agentsAB)
	if errOf(r.sent[len(r.sent)-1]) != "" {
		t.Fatal("a good file did not clear the reason")
	}
}

func TestAgentsWatcherReportsOnConnect(t *testing.T) {
	r := newAgentsRig(t, agentsA)
	r.fail = ErrNoConnection
	r.edit(agentsAB)
	r.edit(`{`)
	r.fail = nil
	r.w.OnConnected()
	if len(r.sent) != 1 || agentNames(r.sent[0]) != "a,b" || errOf(r.sent[0]) == "" {
		t.Fatalf("sent %+v", r.sent)
	}
}

// At start there is no earlier set: the error is the caller's.
func TestAgentsWatcherLoadFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	if err := NewAgentsWatcher(path, nil, nil).Load(); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	os.WriteFile(path, []byte(`{"agents":[{"bin":"a","x":1}]}`), 0o600)
	if err := NewAgentsWatcher(path, nil, nil).Load(); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("refused: %v", err)
	}
	os.WriteFile(path, []byte(agentsA), 0o600)
	if err := NewAgentsWatcher(path, nil, nil).Load(); err != nil {
		t.Fatalf("good: %v", err)
	}
}

// The largest file's message with the longest reason fits the smallest
// datagram a udp path is given.
func TestRunnerAgentsFitsOneDatagram(t *testing.T) {
	const floor = 1170
	agents := []string{`{"bin":"/x/` + strings.Repeat("b", 250) + `","name":"d"}`}
	left := maxAgentNameBytes - 2
	for i := 0; left >= 4; i++ { // many short names: the most framing
		agents = append(agents, `{"name":"`+string([]rune{rune('A' + i/26/26), rune('A' + i/26%26), rune('A' + i%26)})+`","bin":"/x/a"}`)
		left -= 4
	}
	ps := mustAgents(t, `{"agents":[`+strings.Join(agents, ",")+`]}`)
	m := protocol.RunnerMessage{Kind: protocol.RunnerMessageType_RunnerAgents}
	m.SetRunnerAgents(RunnerAgentsOf(ps, strings.Repeat("e", maxFileErrorLen)))
	b, err := m.Append([]byte{0})
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > floor {
		t.Fatalf("%d bytes, over %d", len(b), floor)
	}
	var got protocol.RunnerMessage
	if err := got.DecodeExact(b[1:]); err != nil || len(got.RunnerAgents().AgentProfiles) != len(agents) {
		t.Fatalf("round trip: %v", err)
	}
}

// The hello of a connection made after a reread registers the reread agents.
func TestHelloCarriesTheRereadAgents(t *testing.T) {
	r := newAgentsRig(t, agentsA)
	cfg := Config{Profiles: mustAgents(t, agentsBA), AgentsState: r.w.State}
	names := func() string {
		h := buildRunnerHello(cfg)
		return agentNames(protocol.RunnerAgents{AgentProfiles: h.AgentProfiles}) + " " + string(h.AgentBin)
	}
	if got := names(); got != "a a" {
		t.Fatalf("hello %q", got)
	}
	r.edit(agentsAB)
	if got := names(); got != "a,b a" {
		t.Fatalf("hello after a reread %q", got)
	}
}

const boxed = `{"agents":[{"bin":"/x/a"},{"name":"b","bin":"/x/b","isolated":true,"execEntry":["enter"],"forwardEntry":["fwd"],"transcriptStore":"old"}]}`

// A task answers from the profile its last run here started under, whatever
// the file says since: removed, redefined, and after the run ended.
func TestRunningTaskKeepsItsProfile(t *testing.T) {
	st := NewAgentsState(mustAgents(t, boxed))
	s := &Session{agentsState: st, reg: NewTaskRegistry()}
	tid := protocol.TaskID{Id: [16]byte{1}}
	id := hex.EncodeToString(tid.Id[:])
	b, _ := st.Load().Resolve("b")
	s.reg.setLaunched(id, b)

	place := func(id, name string) (string, string) {
		req := &protocol.RunnerExecRunRequest{}
		body := &protocol.RunnerExecRunBody{}
		body.SetAgentProfile([]byte(name))
		var a protocol.ExecArg
		a.SetArg([]byte("ls"))
		body.Argv.SetArgv([]protocol.ExecArg{a})
		argv, why := execPlaceArgv(s.profilesFor(id, name), req, body)
		return strings.Join(argv, " "), why
	}
	for name, file := range map[string]string{
		"unchanged":       boxed,
		"removed":         agentsA,
		"on the host now": agentsAB,
	} {
		st.Store(mustAgents(t, file))
		if argv, why := place(id, "b"); argv != "enter ls" || why != "" {
			t.Errorf("%s: exec %q %q, want the entry it started with", name, argv, why)
		}
		if entry, why := s.profilesFor(id, "b").ForwardPlace("b"); len(entry) != 1 || why != "" {
			t.Errorf("%s: forward %v %q", name, entry, why)
		}
	}

	// A task this process did not start has only the file as it is now.
	other := strings.Repeat("02", 16)
	st.Store(mustAgents(t, boxed))
	if argv, _ := place(other, "b"); argv != "enter ls" {
		t.Errorf("unknown task, same profile: %q", argv)
	}
	st.Store(mustAgents(t, agentsA))
	if argv, why := place(other, "b"); argv != "" || !strings.Contains(why, `"b"`) {
		t.Errorf("unknown task, profile gone: %q %q", argv, why)
	}
	// The task ran under another agent elsewhere since: not this record.
	st.Store(mustAgents(t, agentsAB))
	if argv, _ := place(id, "a"); argv != "ls" {
		t.Errorf("record of another agent used: %q", argv)
	}
}

// Transcripts are read from the stores in use now and the task's own: a store
// added later is read for a task already recorded, and one removed is not lost.
func TestTranscriptStoresNowAndOfTheTask(t *testing.T) {
	st := NewAgentsState(mustAgents(t, boxed))
	s := &Session{agentsState: st, reg: NewTaskRegistry()}
	id := strings.Repeat("01", 16)
	a, _ := st.Load().Resolve("a")
	b, _ := st.Load().Resolve("b")
	kinds := func(id string) string {
		var out []string
		for _, x := range s.profilesNowAndOf(id).TranscriptStores() {
			out = append(out, x.Kind+"="+strings.Join(x.Bins, "+"))
		}
		return strings.Join(out, " ")
	}
	s.reg.setLaunched(id, a) // started with no store
	st.Store(mustAgents(t, `{"agents":[{"bin":"/x/a","transcriptStore":"new"}]}`))
	if got := kinds(id); got != "new=/x/a" {
		t.Errorf("a store added after the start: %q", got)
	}
	s.reg.setLaunched(id, b)
	if got := kinds(id); got != "new=/x/a old=/x/b" {
		t.Errorf("a store removed after the start: %q", got)
	}
	st.Store(mustAgents(t, boxed))
	if got := kinds(id); got != "old=/x/b" {
		t.Errorf("unchanged: %q, want the bin once", got)
	}
	if got := kinds("other"); got != "old=/x/b" {
		t.Errorf("another task: %q", got)
	}
	// The usage reader, which outlives the Session, asks at each read.
	tid := protocol.TaskID{Id: [16]byte{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1}}
	s.startUsage(tid, "/r", false)
	st.Store(mustAgents(t, `{"agents":[{"bin":"/x/a","transcriptStore":"new"}]}`))
	var got []transcriptproto.Store = s.reg.usage.tasks[id].stores()
	if len(got) != 2 || got[0].Kind != "new" || got[1].Kind != "old" {
		t.Errorf("usage stores %+v", got)
	}
}

// An open records the profile it ran, which a reread then does not change; the
// next open of the task takes the profile as it is by then.
func TestOpenRecordsTheProfile(t *testing.T) {
	repo := filepath.ToSlash(t.TempDir())
	file := func(arg string) ProfileSet {
		ps, err := NewProfileSet(AgentProfile{Name: "me", Bin: os.Args[0], AgentArgs: []string{arg},
			OneshotArgv: []string{"-test.run=^$", "--", "{args}", "{prompt}"}, ResumeOneshotArgv: []string{"-test.run=^$", "--", "{args}", "{prompt}"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ps
	}
	st := NewAgentsState(file("one"))
	s := &Session{AllowedRoots: []string{repo}, agentsState: st, Sender: &mockSender{}, Now: time.Now, NoWorktree: true}
	rig := newOpenRig(s)
	tid := protocol.TaskID{Id: [16]byte{7}}
	recorded := func() string {
		p, ok := s.reg.launchedAs(hex.EncodeToString(tid.Id[:]))
		if !ok || p.Name != "me" {
			t.Fatalf("recorded %+v %v", p, ok)
		}
		return strings.Join(p.AgentArgs, " ")
	}
	s.handleOpenExec(context.Background(), rig.oneshot(t, tid, repo, "p"))
	st.Store(file("two"))
	if got := recorded(); got != "one" {
		t.Fatalf("after the reread: %q", got)
	}
	s.handleOpenExec(context.Background(), rig.oneshot(t, tid, repo, "p"))
	if got := recorded(); got != "two" {
		t.Fatalf("after the next open: %q", got)
	}
}

type bodyRecv struct {
	trsf.ReceiveStream
	data []byte
}

func (r *bodyRecv) ReadDirect(uint64) ([]byte, bool, error) {
	d := r.data
	r.data = nil
	return d, true, nil
}

// The handlers themselves ask the task's own profile, not the file as it is
// now: each is driven whole after a reread that would send it to the host.
func TestHandlersUseTheTasksProfile(t *testing.T) {
	noop := []string{os.Args[0], "-test.run=^$", "--"} // runs whatever follows as ignored arguments
	profile := func(isolated bool) ProfileSet {
		p := AgentProfile{Name: "b", Bin: "x"}
		if isolated {
			p.Isolated, p.ExecEntry, p.ForwardEntry = true, noop, noop
		}
		ps, err := NewProfileSet(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ps
	}
	s, ms, tid, streams := placeSession(t)
	id := hex.EncodeToString(tid.Id[:])
	s.agentsState = NewAgentsState(profile(true))
	repo := filepath.ToSlash(t.TempDir())

	// The command exists nowhere, so it succeeds only through the entry.
	execKind := func() (protocol.ExecEventKind, string) {
		t.Helper()
		req, body := execPlaceReq(t, false, "b", "/nonexistent/harness-test-command")
		req.TaskId, req.ExecId, req.StreamId, req.BodyStreamId = tid, 1, 9, 11
		req.SetModePresent(true)
		req.SetNoWorktree(true)
		body.SetRepoPath([]byte(repo))
		streams.recv = map[trsf.StreamID]trsf.ReceiveStream{11: &bodyRecv{data: body.MustAppend(nil)}}
		streams.streams = map[trsf.StreamID]trsf.BidirectionalStream{9: &noopBidiStream{streamID: 9}}
		s.handleExecRun(context.Background(), req)
		ms.mu.Lock()
		defer ms.mu.Unlock()
		for i := len(ms.sent) - 1; i >= 0; i-- {
			var m protocol.RunnerMessage
			if err := m.DecodeExactCopy(ms.sent[i][1:]); err == nil && m.ExecRunFinished() != nil {
				return m.ExecRunFinished().Kind, string(m.ExecRunFinished().Detail)
			}
		}
		t.Fatal("no ExecRunFinished")
		return 0, ""
	}
	inEntry := func() bool {
		t.Helper()
		sockets, why := s.forwardSocketsFor(id, "b", false)
		if why != "" {
			t.Fatal(why)
		}
		_, ok := sockets.(helperSockets)
		return ok
	}

	b, _ := s.profiles().Resolve("b")
	s.reg.setLaunched(id, b)
	s.agentsState.Store(profile(false))
	if kind, why := execKind(); kind == protocol.ExecEventKind_Failed {
		t.Errorf("exec left the task's entry after a reread: %v %q", kind, why)
	}
	if !inEntry() {
		t.Error("forward left the task's entry after a reread")
	}
	// Control: started under the reread profile, both are on the host.
	b, _ = s.profiles().Resolve("b")
	s.reg.setLaunched(id, b)
	if kind, _ := execKind(); kind != protocol.ExecEventKind_Failed {
		t.Errorf("control: exec of a command that does not exist: %v", kind)
	}
	if inEntry() {
		t.Error("control: forward of a host task went through an entry")
	}

	// A transcript written by an agent since removed is still listed.
	f := newTranscriptFixture(t)
	f.codexSession(t, f.worktree(), "c1")
	f.s.reg = NewTaskRegistry()
	f.s.agentsState = NewAgentsState(f.s.Profiles)
	codex, _ := f.s.profiles().Resolve("codex")
	claudeOnly, err := NewProfileSet(AgentProfile{Name: "claude", Bin: "claude", TranscriptStore: "claude"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.s.agentsState.Store(claudeOnly)
	list := func() string {
		res, _ := f.answer(t, f.req(protocol.TranscriptOp_Sessions, "", ""))
		return strings.Join(sessionIDs(res), ",")
	}
	if got := list(); got != "" {
		t.Errorf("control: codex is no agent of this task: %q", got)
	}
	f.s.reg.setLaunched(f.task, codex)
	if got := list(); got != "codex:c1" {
		t.Errorf("transcripts of the task's removed agent: %q", got)
	}
}
