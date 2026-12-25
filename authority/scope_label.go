package authority

import (
	"encoding/hex"
	"sort"
	"strings"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// scopeBaseWord is one spelling per value, so ScopeLabel's output parses back
// (cli/verb's ParseScope) to what it came from.
func scopeBaseWord(base protocol.ScopeBase, excludeSelf bool) string {
	if !excludeSelf {
		return base.String()
	}
	if base == protocol.ScopeBase_Subtree {
		return "descendants"
	}
	return base.String() + "-self"
}

// ScopeLabel renders a TaskScope in the grammar --scope and --scope-for take.
// The zero value renders as "subtree".
func ScopeLabel(s protocol.TaskScope) string {
	out := scopeBaseWord(s.Base, s.ExcludeSelf())
	if n := len(s.Ids); n > 0 {
		list := "ids:" + joinTaskIDs(s.Ids)
		if s.Base == protocol.ScopeBase_None && !s.ExcludeSelf() {
			// none is the implied base of a bare id list; writing it would be noise.
			out = list
		} else {
			out += "+" + list
		}
	}
	if len(s.VisIds) > 0 {
		out += "+vis-ids:" + joinTaskIDs(s.VisIds)
	}
	if s.VisBasePresent() {
		out = s.VisBase.String() + "/" + out
	}
	return out
}

func joinTaskIDs(in []protocol.TaskID) string {
	ids := make([]string, 0, len(in))
	for _, id := range in {
		ids = append(ids, hex.EncodeToString(id.Id[:]))
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}
