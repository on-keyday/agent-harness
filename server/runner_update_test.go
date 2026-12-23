package server

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/appwire"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/objtrsf/objproto"
)

// runner update, the server's half (docs/superpowers/specs/2026-12-19-runner-update-design.md §4).

type updateFixture struct {
	*kickFixture
	keys     *RunnerKeyStore
	notifyMu sync.Mutex
	notified []protocol.NotifyEvent
}

func newUpdateFixture(t *testing.T) *updateFixture {
	t.Helper()
	f := &updateFixture{kickFixture: newKickFixture(t)}
	keys, err := LoadRunnerKeyStore("", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.keys = keys
	f.h.RunnerKeys = keys
	f.h.UpdateReturnWindow = 200 * time.Millisecond
	f.h.OnNotify = func(_ string, ev protocol.NotifyEvent) protocol.NotifyEvent {
		f.notifyMu.Lock()
		f.notified = append(f.notified, ev)
		f.notifyMu.Unlock()
		return ev
	}
	return f
}

func (f *updateFixture) newKey(t *testing.T, label string) ed25519.PublicKey {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(nil)
	if _, err := f.keys.Enroll(RunnerKeyRecord{Key: pub, Label: label}); err != nil {
		t.Fatal(err)
	}
	return pub
}

// add registers a runner of key with the update feature, advertising targets.
func (f *updateFixture) add(t *testing.T, cid, identity string, key ed25519.PublicKey, targets []string, tasks ...string) RunnerEntry {
	t.Helper()
	id := pcid(t, cid)
	active := map[string]struct{}{}
	for _, task := range tasks {
		active[task] = struct{}{}
	}
	e := &RunnerEntry{ID: id, Identity: runnerIDOf(identity), Hostname: "h-" + identity, Key: key,
		Conn: &fakeConn{id: id}, ActiveTasks: active, MaxTasks: 4, RunnerUpdate: true, UpdateTargets: targets}
	if _, err := f.n.reg.Add(e); err != nil {
		t.Fatal(err)
	}
	got, _ := f.n.reg.Get(id)
	return got
}

func (f *updateFixture) update(t *testing.T, prefix string, force bool) (protocol.RunnerUpdateStatus, *protocol.RunnerUpdateBody) {
	t.Helper()
	conn := keyVerbConn(f.h)
	r := protocol.RunnerUpdateRequest{}
	r.SetPrefix([]byte(prefix))
	r.SetForce(force)
	req := &protocol.TaskControlRequest{Header: protocol.TaskControlRequestHeader{Kind: protocol.TaskControlKind_RunnerUpdate, RequestId: 7}}
	req.SetRunnerUpdate(r)
	f.h.Handle(conn, encodeTaskControlRequest(t, req))
	var resp protocol.TaskControlResponse
	eventually(t, "a runner_update answer", func() bool {
		conn.sentMu.Lock()
		n := len(conn.sent)
		conn.sentMu.Unlock()
		if n == 0 {
			return false
		}
		resp = lastTaskControlResponse(t, conn)
		return resp.RunnerUpdate() != nil
	})
	u := resp.RunnerUpdate()
	if u.StreamId == 0 {
		return u.Status, nil
	}
	var body protocol.RunnerUpdateBody
	if err := body.DecodeExact(conn.sendStreamBytes(t, u.StreamId)); err != nil {
		t.Fatal(err)
	}
	return u.Status, &body
}

// runUpdateSentTo is the target string of each run_update sent on c.
func runUpdateSentTo(c ConnHandle) []string {
	fc := c.(*fakeConn)
	fc.sentMu.Lock()
	defer fc.sentMu.Unlock()
	var out []string
	for _, b := range fc.sent {
		if len(b) == 0 || appwire.AppKind(b[0]) != appwire.AppKind_RunnerControl {
			continue
		}
		var req protocol.RunnerRequest
		if _, err := req.Decode(b[1:]); err == nil && req.Kind == protocol.RunnerRequestType_RunUpdate {
			out = append(out, string(req.RunUpdate().Target.Name))
		}
	}
	return out
}

func (f *updateFixture) texts() []string {
	f.notifyMu.Lock()
	defer f.notifyMu.Unlock()
	var out []string
	for _, ev := range f.notified {
		out = append(out, string(ev.Text))
	}
	return out
}

func TestRunnerUpdateRefusals(t *testing.T) {
	f := newUpdateFixture(t)
	if st, _ := f.update(t, "ffffffff", false); st != protocol.RunnerUpdateStatus_NotFound {
		t.Fatalf("no such runner: %v", st)
	}
	f.add(t, "ws:127.0.0.1:9700-1", "twin-a", f.newKey(t, "twin-a"), nil)
	f.add(t, "ws:127.0.0.1:9701-1", "twin-b", f.newKey(t, "twin-b"), nil)
	if st, _ := f.update(t, identityHex("twin-a")[:8], false); st != protocol.RunnerUpdateStatus_AmbiguousPrefix {
		t.Fatalf("ambiguous: %v", st)
	}

	// No updater; a mistyped advertised string is named.
	lab := f.add(t, "ws:127.0.0.1:9702-1", "lab", f.newKey(t, "lab-s2"), nil)
	f.add(t, "ws:127.0.0.1:9703-1", "gmk", f.newKey(t, "gmk"), []string{"lab-s3"})
	st, body := f.update(t, lab.Identity.Hex(), false)
	if st != protocol.RunnerUpdateStatus_NoUpdater || body == nil || len(body.Unresolved) != 1 || string(body.Unresolved[0].Name) != "lab-s3" {
		t.Fatalf("no_updater: %v %+v", st, body)
	}

	// Two advertisers of one key: ambiguous, both named, none asked.
	a := f.add(t, "ws:127.0.0.1:9704-1", "up-a", f.newKey(t, "up-a"), []string{"lab-s2"})
	b := f.add(t, "ws:127.0.0.1:9705-1", "up-b", f.newKey(t, "up-b"), []string{"lab-s2"})
	st, body = f.update(t, lab.Identity.Hex(), false)
	if st != protocol.RunnerUpdateStatus_AmbiguousUpdater || body == nil || len(body.Updaters) != 2 {
		t.Fatalf("ambiguous_updater: %v %+v", st, body)
	}
	if len(runUpdateSentTo(a.Conn))+len(runUpdateSentTo(b.Conn)) != 0 {
		t.Fatal("an ambiguous update asked a runner")
	}
	f.n.reg.Remove(b.ID)

	// The success, then a second press inside the lock.
	if st, body = f.update(t, lab.Identity.Hex(), false); st != protocol.RunnerUpdateStatus_Started || body == nil || len(body.Updaters) != 1 {
		t.Fatalf("started: %v %+v", st, body)
	}
	if got := runUpdateSentTo(a.Conn); len(got) != 1 || got[0] != "lab-s2" {
		t.Fatalf("run_update sent %q, want the advertised string", got)
	}
	if st, _ := f.update(t, lab.Identity.Hex(), false); st != protocol.RunnerUpdateStatus_AlreadyRunning {
		t.Fatalf("second press: %v", st)
	}
}

func TestRunnerUpdateInUseCountsEveryRunnerOfTheKey(t *testing.T) {
	f := newUpdateFixture(t)
	key := f.newKey(t, "lab")
	target := f.add(t, "ws:127.0.0.1:9710-1", "lab-a", key, nil)
	f.add(t, "ws:127.0.0.1:9711-1", "lab-b", key, nil, "00112233445566778899aabbccddeeff")
	up := f.add(t, "ws:127.0.0.1:9712-1", "gmk", f.newKey(t, "gmk"), []string{"lab"})
	st, body := f.update(t, target.Identity.Hex(), false)
	if st != protocol.RunnerUpdateStatus_InUse || body == nil || len(body.Tasks) != 1 {
		t.Fatalf("in_use: %v %+v", st, body)
	}
	if len(runUpdateSentTo(up.Conn)) != 0 {
		t.Fatal("a refused update asked the updater")
	}
	if st, _ := f.update(t, target.Identity.Hex(), true); st != protocol.RunnerUpdateStatus_Started {
		t.Fatalf("forced: %v", st)
	}
}

func TestRunnerUpdateResolvesSelfLabelAndPrefix(t *testing.T) {
	keys := []RunnerKeyRecord{}
	mk := func(label string) ed25519.PublicKey {
		pub, _, _ := ed25519.GenerateKey(nil)
		keys = append(keys, RunnerKeyRecord{Key: pub, Label: label})
		return pub
	}
	self, lab, dup1, _ := mk("gmk"), mk("lab-s2"), mk("twin"), mk("twin")
	for _, tc := range []struct {
		s    string
		want ed25519.PublicKey
	}{
		{"self", self},
		{"lab-s2", lab},
		{hex.EncodeToString(dup1)[:12], dup1},
		{"twin", nil},   // a label two keys hold
		{"nosuch", nil}, // nothing
		{"abc", nil},    // too short for a prefix
	} {
		got, ok := resolveUpdateTarget(tc.s, self, keys)
		if (tc.want == nil) != !ok || (ok && !got.Equal(tc.want)) {
			t.Errorf("%q: got %x, %v", tc.s, got, ok)
		}
	}
}

func TestRunnerUpdateNeverSentToARunnerWithoutTheFeature(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9720-1", "lab", f.newKey(t, "lab"), nil)
	old := f.add(t, "ws:127.0.0.1:9721-1", "old", f.newKey(t, "old"), nil)
	f.n.reg.SetUpdateTargets(old.ID, []string{"lab"})
	f.n.reg.mu.Lock()
	f.n.reg.runners[old.ID].RunnerUpdate = false
	f.n.reg.mu.Unlock()
	if st, _ := f.update(t, lab.Identity.Hex(), false); st != protocol.RunnerUpdateStatus_NoUpdater {
		t.Fatalf("an updater without the feature: %v", st)
	}
	if len(runUpdateSentTo(old.Conn)) != 0 {
		t.Fatal("run_update sent to a runner without the feature")
	}
}

func TestRunnerUpdateLockEnds(t *testing.T) {
	for _, end := range []string{"update_ended", "return", "updater_gone", "timeout"} {
		t.Run(end, func(t *testing.T) {
			f := newUpdateFixture(t)
			if end != "timeout" {
				f.h.UpdateReturnWindow = time.Hour // only this end may release it
			}
			labKey := f.newKey(t, "lab")
			lab := f.add(t, "ws:127.0.0.1:9730-1", "lab", labKey, nil)
			up := f.add(t, "ws:127.0.0.1:9731-1", "gmk", f.newKey(t, "gmk"), []string{"lab"})
			if st, _ := f.update(t, lab.Identity.Hex(), false); st != protocol.RunnerUpdateStatus_Started {
				t.Fatalf("first: %v", st)
			}
			switch end {
			case "update_ended":
				var ue protocol.UpdateEnded
				ue.Target.SetName([]byte("lab"))
				f.h.updateEnded(up, ue)
			case "return":
				f.n.reg.Remove(lab.ID)
				lab = f.add(t, "ws:127.0.0.1:9732-1", "lab2", labKey, nil)
				f.h.updateRunnerAdded(lab)
			case "updater_gone":
				f.h.updateRunnerRemoved(up.ID)
			case "timeout":
				time.Sleep(400 * time.Millisecond)
			}
			if st, _ := f.update(t, lab.Identity.Hex(), false); st != protocol.RunnerUpdateStatus_Started {
				t.Fatalf("after %s: %v, want the lock released", end, st)
			}
		})
	}
}

func TestRunnerUpdateReturnNotifies(t *testing.T) {
	f := newUpdateFixture(t)
	labKey := f.newKey(t, "lab")
	lab := f.add(t, "ws:127.0.0.1:9740-1", "lab", labKey, nil)
	f.add(t, "ws:127.0.0.1:9741-1", "gmk", f.newKey(t, "gmk"), []string{"lab"})
	if st, _ := f.update(t, lab.Identity.Hex(), false); st != protocol.RunnerUpdateStatus_Started {
		t.Fatalf("start: %v", st)
	}
	back := RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9742-1"), Key: labKey, Build: &protocol.RunnerBuild{}}
	back.Build.SetRevision([]byte(strings.Repeat("ab", 20)))
	f.h.updateRunnerAdded(back)
	rec, ok := f.h.lastUpdate(labKey)
	if !ok || rec.Returned != protocol.UpdateReturnState_Back || string(rec.Rev) != strings.Repeat("ab", 20) || rec.SameBuild() {
		t.Fatalf("record %+v %v", rec, ok)
	}
	if got := f.texts(); len(got) != 0 {
		t.Fatalf("notified %q: the outcome is on the row, not in the feed", got)
	}

	// Not back within the window.
	g := newUpdateFixture(t)
	glKey := g.newKey(t, "lab")
	gl := g.add(t, "ws:127.0.0.1:9743-1", "lab", glKey, nil)
	g.add(t, "ws:127.0.0.1:9744-1", "gmk", g.newKey(t, "gmk"), []string{"lab"})
	g.update(t, gl.Identity.Hex(), false)
	if rec, ok := g.h.lastUpdate(glKey); !ok || rec.Returned != protocol.UpdateReturnState_Waiting || rec.Command != protocol.UpdateCommandState_Pending {
		t.Fatalf("a started update's record %+v %v", rec, ok)
	}
	eventually(t, "not back", func() bool {
		rec, ok := g.h.lastUpdate(glKey)
		return ok && rec.Returned == protocol.UpdateReturnState_NotBack
	})
	if got := g.texts(); len(got) != 0 {
		t.Fatalf("notified %q", got)
	}
}

func TestRunnerUpdateSameBuildIsSaid(t *testing.T) {
	f := newUpdateFixture(t)
	labKey := f.newKey(t, "lab")
	rev := strings.Repeat("cd", 20)
	lab := f.add(t, "ws:127.0.0.1:9745-1", "lab", labKey, nil)
	f.n.reg.mu.Lock()
	f.n.reg.runners[lab.ID].Build = &protocol.RunnerBuild{}
	f.n.reg.runners[lab.ID].Build.SetRevision([]byte(rev))
	f.n.reg.mu.Unlock()
	f.add(t, "ws:127.0.0.1:9746-1", "gmk", f.newKey(t, "gmk"), []string{"lab"})
	f.update(t, lab.Identity.Hex(), false)
	back := RunnerEntry{ID: pcid(t, "ws:127.0.0.1:9747-1"), Key: labKey, Build: &protocol.RunnerBuild{}}
	back.Build.SetRevision([]byte(rev))
	f.h.updateRunnerAdded(back)
	if rec, ok := f.h.lastUpdate(labKey); !ok || !rec.SameBuild() {
		t.Fatalf("record %+v %v", rec, ok)
	}
}

func TestUpdateEndedIsRecorded(t *testing.T) {
	f := newUpdateFixture(t)
	labKey := f.newKey(t, "lab")
	lab := f.add(t, "ws:127.0.0.1:9750-1", "lab", labKey, nil)
	up := f.add(t, "ws:127.0.0.1:9751-1", "gmk", f.newKey(t, "gmk"), []string{"lab"})
	f.update(t, lab.Identity.Hex(), false)
	ue := protocol.UpdateEnded{Outcome: protocol.UpdateOutcome_Exited, ExitCode: 3}
	ue.Target.SetName([]byte("lab"))
	ue.SetLogPath([]byte("/s/harness/runner-update/lab.log"))
	f.h.updateEnded(up, ue)
	rec, ok := f.h.lastUpdate(labKey)
	if !ok || rec.Command != protocol.UpdateCommandState_Exited || rec.ExitCode != 3 || rec.Returned != protocol.UpdateReturnState_Waiting {
		t.Fatalf("record %+v %v", rec, ok)
	}
	if got := f.texts(); len(got) != 0 {
		t.Fatalf("notified %q", got)
	}
	// It rides the row of every runner of the key.
	list := f.h.runnersFor(pOf(f.h, operatorConn(f.h, "9752").ConnectionID()).RunnerView())
	for i := range list {
		if list[i].Id == lab.Identity {
			if lu := list[i].LastUpdate(); lu == nil || lu.ExitCode != 3 {
				t.Fatalf("row's last update %+v", lu)
			}
			return
		}
	}
	t.Fatal("no row for the target")
}

func TestRunnersForSetsTheUpdater(t *testing.T) {
	f := newUpdateFixture(t)
	lab := f.add(t, "ws:127.0.0.1:9760-1", "lab", f.newKey(t, "lab"), nil)
	gmk := f.add(t, "ws:127.0.0.1:9761-1", "gmk", f.newKey(t, "gmk"), []string{"lab", "self"})
	lone := f.add(t, "ws:127.0.0.1:9762-1", "lone", f.newKey(t, "lone"), nil)
	rows := map[protocol.RunnerID]*protocol.RunnerInfo{}
	list := f.h.runnersFor(pOf(f.h, operatorConn(f.h, "9763").ConnectionID()).RunnerView())
	for i := range list {
		rows[list[i].Id] = &list[i]
	}
	if u := rows[lab.Identity].Updater(); u == nil || u.Id != gmk.Identity {
		t.Fatalf("lab's updater %+v, want gmk", u)
	}
	if u := rows[gmk.Identity].Updater(); u == nil || u.Id != gmk.Identity {
		t.Fatalf("gmk's updater %+v, want itself (self)", u)
	}
	if rows[lone.Identity].UpdaterPresent() {
		t.Fatal("a runner nobody updates has an updater")
	}
}

// The hello's answer says this server reads update_targets, old and new
// hellos alike.
func TestHelloAnswerReadsUpdateTargets(t *testing.T) {
	for _, v2 := range []bool{false, true} {
		if r := answerRig(t, v2, ReadoptResult{}); !r.ReadsUpdateTargets() {
			t.Fatalf("bodies_v2=%v: the answer does not set reads_update_targets", v2)
		}
	}
}

// update_targets replaces the runner's list; update_ended reaches the hook.
func TestRunnerMessagesReachTheEntryAndTheHook(t *testing.T) {
	r := newReloadRig(t, []string{"/a"}, 2)
	var ut protocol.UpdateTargets
	var n protocol.UpdateTargetName
	n.SetName([]byte("lab"))
	ut.SetTargets([]protocol.UpdateTargetName{n})
	m := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_UpdateTargets}
	m.SetUpdateTargets(ut)
	if e := r.send(t, m); len(e.UpdateTargets) != 1 || e.UpdateTargets[0] != "lab" {
		t.Fatalf("entry targets %q", e.UpdateTargets)
	}
	var got []string
	r.rh.OnUpdateEnded = func(e RunnerEntry, ue protocol.UpdateEnded) { got = append(got, string(ue.Target.Name)) }
	em := &protocol.RunnerMessage{Kind: protocol.RunnerMessageType_UpdateEnded}
	var ue protocol.UpdateEnded
	ue.Target.SetName([]byte("lab"))
	em.SetUpdateEnded(ue)
	r.send(t, em)
	if len(got) != 1 || got[0] != "lab" {
		t.Fatalf("hook got %q", got)
	}
}

func TestRunnerEntryReadsTheUpdateFeature(t *testing.T) {
	var hl protocol.RunnerHello
	hl.Version = 3
	var f protocol.RunnerFeatures
	f.SetRunnerUpdate(true)
	hl.SetFeatures(f)
	if e := runnerEntryFromHello(objproto.ConnectionID{}, hl, 1, time.Now()); !e.RunnerUpdate {
		t.Fatal("the hello's runner_update did not reach the entry")
	}
}
