package gate

import (
	"log/slog"

	"github.com/on-keyday/agent-harness/authority"
	"github.com/on-keyday/agent-harness/runner/protocol"
)

// TranscriptStores is which transcript stores one request may read: every one,
// or a list of store kinds. Only RequireTranscriptStores makes one that reads
// anything: the zero value is limited to none.
type TranscriptStores struct {
	kinds []string
	all   bool
}

// Limited is the store kinds a request must be restricted to; limited is false
// when every store may be read.
func (s TranscriptStores) Limited() (kinds []string, limited bool) { return s.kinds, !s.all }

// RequireTranscriptStores is what the caller may read of the task the Router
// admitted for a transcript request of kind, with transcript_read's condition
// left out: the check that condition gets (agents-condition spec A14).
func (p Principal) RequireTranscriptStores(admitted TaskPermit, kind protocol.TaskControlKind) (TranscriptStores, Verdict) {
	target := admittedTarget(admitted, kind)
	bit, ok := authority.CentralCap(kind)
	if target == "" || !ok {
		slog.Error("gate: RequireTranscriptStores without the admission of its kind", "kind", kind)
		return TranscriptStores{}, outsideCondition()
	}
	if !p.Has(bit) {
		return TranscriptStores{}, denied(bit)
	}
	all, reached, cond := p.ConditionedActionSet(bit, p.f.Children())
	if !all && !reached[target] {
		return TranscriptStores{}, notFound()
	}
	kinds, limited := cond.ReadableStores()
	return TranscriptStores{kinds: kinds, all: !limited}, allowed()
}
