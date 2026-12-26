package protocol

import "strings"

// OperatorOn is the operator using the program s.
func OperatorOn(s ClientSurface) Caller {
	return Caller{Kind: CallerKind_Operator, Surface: s}
}

// CallerOf is a caller of kind k whose program is not known, or that has none
// (a schedule's firing, an issue's decision).
func CallerOf(k CallerKind) Caller { return Caller{Kind: k} }

// ActsAsTask reports whether k speaks for a task, whose caps and scope bound
// it, rather than for the operator.
func (k CallerKind) ActsAsTask() bool {
	return k == CallerKind_Agent || k == CallerKind_Credential
}

// Word is k in lower case, "" for unspecified.
func (k CallerKind) Word() string {
	if k == CallerKind_Unspecified {
		return ""
	}
	return strings.ToLower(k.String())
}

// Word is s in lower case, "" for unspecified.
func (s ClientSurface) Word() string {
	if s == ClientSurface_Unspecified {
		return ""
	}
	return strings.ToLower(s.String())
}

// Label is the one short form of a caller every surface shows. The operator is
// named by the program alone (`cli`, `tui`, `webui`); any other caller by who
// it is, followed by its program when that is known (`agent/cli`,
// `credential/webui`, `schedule`). "-" when no caller was recorded.
func (c Caller) Label() string {
	kind, surface := c.Kind.Word(), c.Surface.Word()
	switch {
	case kind == "":
		return "-"
	case surface == "":
		return kind
	case c.Kind == CallerKind_Operator:
		return surface
	}
	return kind + "/" + surface
}
