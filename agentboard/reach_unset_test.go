package agentboard

import (
	"errors"
	"testing"
	"time"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// B4 (authz gate spec §6.1): a board with no reach source allows nothing.
// The unset decision source has no allowing value; the server always sets
// one (SetBoard), and a test that wants a permissive board says so.
func TestNoReachSourceAllowsNothing(t *testing.T) {
	b := New(Config{RingN: 8, TopicTTL: time.Hour, MaxTopics: 64, MaxPayload: 1024})
	t.Cleanup(func() { b.Close() })
	me, other := tidN(2), tidN(3)
	c := b.Attach(protocol.RunnerID{}, me, "h", "bash")
	recv := b.Attach(protocol.RunnerID{}, other, "h", "bash")
	own := SelfTopic(me)
	for _, topic := range []string{own, "free", treeOf(me)} {
		if b.Readable(c, topic) {
			t.Errorf("Readable(%s)", topic)
		}
		if b.Publishable(c, topic) {
			t.Errorf("Publishable(%s)", topic)
		}
		if b.PublishableBy(me, topic) {
			t.Errorf("PublishableBy(%s)", topic)
		}
		if b.GrantableBy(me, topic) {
			t.Errorf("GrantableBy(%s)", topic)
		}
	}
	if err := b.SubscribeTask(other, "free"); !errors.Is(err, ErrNotPermitted) {
		t.Errorf("SubscribeTask = %v, want ErrNotPermitted", err)
	}
	if err := b.Join(other, treeOf(other)); err == nil {
		t.Error("Join of a tree topic succeeded with no reach source")
	}
	// Delivery reads reach too: a subscriber is reached by nothing.
	recv.task.addPattern("free")
	if _, delivered, err := b.Send("free", []byte("x"), protocol.RunnerID{}, me, "", "", 0); err != nil || delivered != 0 {
		t.Errorf("Send delivered to %d (err %v), want 0", delivered, err)
	}
}
