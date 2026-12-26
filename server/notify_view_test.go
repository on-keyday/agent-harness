package server

import (
	"bytes"
	"slices"
	"testing"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/pubsub"
	pubsubproto "github.com/on-keyday/agent-harness/pubsub/protocol"
	"github.com/on-keyday/agent-harness/runner/protocol"
	"github.com/on-keyday/agent-harness/server/gate"
	"github.com/on-keyday/agent-harness/topics"
	"github.com/on-keyday/objtrsf/objproto"
	"github.com/on-keyday/objtrsf/trsf"
)

// notifyStream records the text of every notification a subscriber is sent.
type notifyStream struct {
	*recordingStream
	texts []string
}

func (s *notifyStream) AppendData(_ bool, data ...[]byte) error {
	var f pubsubproto.PubSubFrame
	if _, err := f.Decode(bytes.Join(data, nil)); err != nil {
		return err
	}
	var ev protocol.NotifyEvent
	if err := ev.DecodeExact(f.Data); err != nil {
		return err
	}
	s.texts = append(s.texts, string(ev.Text))
	return nil
}

func (s *notifyStream) take() []string {
	out := s.texts
	s.texts = nil
	return out
}

type notifyTransport struct {
	recordingTransport
	stream *notifyStream
}

func (t *notifyTransport) CreateBidirectionalStream() trsf.BidirectionalStream {
	t.stream = &notifyStream{recordingStream: &recordingStream{}}
	return t.stream
}

func watchNotifications(t *testing.T, s *Server, cid objproto.ConnectionID) *notifyStream {
	t.Helper()
	tp := &notifyTransport{}
	sub := joinAsConnection(s, pubsub.NewSubscriber(cid, tp), cid)
	if resp := s.pubsub.Subscribe(1, topics.Notifications(), "test", sub); resp.Status != pubsubproto.Status_Ok {
		t.Fatalf("Subscribe(notifications) status=%v", resp.Status)
	}
	return tp.stream
}

// A notify_view holder is sent the notifications from tasks in the bit's
// scope and no other, in the backlog replayed on JOIN and live alike.
func TestNotifications_FilteredByNotifyViewScope(t *testing.T) {
	const nv = protocol.Capability_NotifyView
	s := New(Config{})
	h := s.taskHandler
	create := func(creator protocol.TaskID, g authority.Grant) string {
		return h.Tasks.Create("/r", "p", protocol.TaskKind_Interactive, protocol.CallerOf(protocol.CallerKind_Agent), creator, "",
			protocol.RunnerSelector{}, nil, g, "claude")
	}
	subtree := authority.Scope{Base: protocol.ScopeBase_Subtree}
	reader := create(protocol.TaskID{}, authority.Grant{Caps: nv, Scope: subtree})
	child := create(hexToTaskID(t, reader), authority.Grant{})
	stranger := create(protocol.TaskID{}, authority.Grant{})
	// Sees every task, but its notify_view covers its own subtree only.
	seesAll := create(protocol.TaskID{}, authority.Grant{Caps: nv, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree,
		VisBasePresent: true, VisBase: protocol.ScopeBase_Global}})
	global := create(protocol.TaskID{}, authority.Grant{Caps: nv, Scope: authority.Scope{Base: protocol.ScopeBase_Global}})
	named := create(protocol.TaskID{}, authority.Grant{Caps: nv, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: nv, Base: protocol.ScopeBase_None, IDs: []string{stranger}}}}})
	namesChild := create(protocol.TaskID{}, authority.Grant{Caps: nv, Scope: authority.Scope{Base: protocol.ScopeBase_Subtree,
		Overrides: []authority.ScopeOverride{{Caps: nv, Base: protocol.ScopeBase_None, IDs: []string{child}}}}})

	emit := func(source, text string) {
		h.OnNotify(source, protocol.NotifyEvent{Origin: protocol.NotifyOrigin_External, TextLen: uint16(len(text)), Text: []byte(text)})
	}
	emitAll := func() {
		emit(reader, "own")
		emit(child, "child")
		emit(stranger, "stranger")
		emit("", "operator")
	}
	every := []string{"own", "child", "stranger", "operator"}
	cases := []struct {
		name, task string // task "" is the operator
		want       []string
	}{
		{"subtree", reader, []string{"own", "child"}},
		{"subtree seeing every task", seesAll, nil},
		{"global", global, every},
		{"a named task", named, []string{"stranger"}},
		{"operator", "", every},
		{"a named task, pruned below", namesChild, []string{"child"}},
	}

	emitAll() // before anyone joins: the backlog
	streams := make([]*notifyStream, len(cases))
	for i, c := range cases {
		cid := tcid("watch-" + c.name)
		if c.task == "" {
			recordOperator(h, cid)
		} else {
			recordTask(t, h, cid, c.task)
		}
		streams[i] = watchNotifications(t, s, cid)
		if got := streams[i].take(); !slices.Equal(got, c.want) {
			t.Errorf("%s: backlog = %q, want %q", c.name, got, c.want)
		}
	}
	emitAll()
	for i, c := range cases {
		if got := streams[i].take(); !slices.Equal(got, c.want) {
			t.Errorf("%s: live = %q, want %q", c.name, got, c.want)
		}
	}

	// A pruned task leaves its creator's subtree, live and in the backlog; a
	// global scope and a scope naming its id still read what it sent.
	h.Tasks.Finish(child, 0, nil)
	if n, _, _ := h.Tasks.PruneByIDs(nil, []string{child}); n != 1 {
		t.Fatalf("pruned %d tasks, want the child", n)
	}
	emit(child, "after prune")
	if got := streams[0].take(); len(got) != 0 {
		t.Errorf("subtree: %q from a pruned child, want nothing", got)
	}
	if got := streams[2].take(); !slices.Equal(got, []string{"after prune"}) {
		t.Errorf("global: %q from a pruned task, want it", got)
	}
	if got := streams[5].take(); !slices.Equal(got, []string{"after prune"}) {
		t.Errorf("a named task: %q from it once pruned, want it", got)
	}
	lateNamed := tcid("late reader naming the pruned task")
	recordTask(t, h, lateNamed, namesChild)
	if got := watchNotifications(t, s, lateNamed).take(); !slices.Equal(got, []string{"child", "child", "after prune"}) {
		t.Errorf("a named task: backlog after its prune = %q, want all it sent", got)
	}
	late := tcid("late subtree reader")
	recordTask(t, h, late, reader)
	if got := watchNotifications(t, s, late).take(); !slices.Equal(got, []string{"own", "own"}) {
		t.Errorf("subtree: backlog after the prune = %q, want only its own", got)
	}

	// A re-grant applies to a subscriber already joined, both ways.
	regrant := func(g authority.Grant) {
		h.Tasks.SetCaps(gate.TestPermit[gate.Regrant]("", 0), reader, GrantUpdate{Caps: true, Scope: true, To: g}, AuthorityWrite{})
	}
	for _, c := range []struct {
		name string
		g    authority.Grant
		want []string
	}{
		{"widened", authority.Grant{Caps: nv, Scope: authority.Scope{Base: protocol.ScopeBase_Global}}, []string{"stranger", "own"}},
		{"narrowed", authority.Grant{Caps: nv, Scope: subtree}, []string{"own"}},
		{"revoked", authority.Grant{Caps: protocol.Capability_BoardObserve, Scope: authority.Scope{Base: protocol.ScopeBase_Global}}, nil},
	} {
		regrant(c.g)
		emit(stranger, "stranger")
		emit(reader, "own")
		if got := streams[0].take(); !slices.Equal(got, c.want) {
			t.Errorf("%s while joined: live = %q, want %q", c.name, got, c.want)
		}
	}
}
