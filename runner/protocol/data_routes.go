package protocol

import (
	"fmt"
	"io"
)

// DataRoutePolicy is a runner's file_and_forward_routes setting: which
// DataPlaneRoutes it takes for file transfers and port forwards. It says
// nothing about terminals, exec, git or transcripts, which pass through the
// server whatever it holds. The zero value refuses nothing.
type DataRoutePolicy struct {
	RefuseDirect bool // no client is given this runner's address to dial
	RefuseSplice bool // no route on which the server reads the bytes
}

// The three settings an operator may write. Refusing both would leave
// forwarded alone; the wire can carry it and no surface offers it.
var (
	DataRoutesAny      = DataRoutePolicy{}
	DataRoutesNoDirect = DataRoutePolicy{RefuseDirect: true}
	DataRoutesNoSplice = DataRoutePolicy{RefuseSplice: true}
)

// DataRoutesOutOfScope is what the setting does not cover, for every surface
// that shows it.
const DataRoutesOutOfScope = "file transfers and port forwards only: terminals, exec and git still pass through the server, which can read them"

// Refuses reports whether the setting refuses r.
func (p DataRoutePolicy) Refuses(r DataPlaneRoute) bool {
	switch r {
	case DataPlaneRoute_Splice:
		return p.RefuseSplice
	case DataPlaneRoute_Direct:
		return p.RefuseDirect
	}
	return false
}

// String is the word the roots file and the command line take.
func (p DataRoutePolicy) String() string {
	switch p {
	case DataRoutesAny:
		return "any"
	case DataRoutesNoDirect:
		return "no-direct"
	case DataRoutesNoSplice:
		return "no-splice"
	}
	return "forwarded-only"
}

// ParseDataRoutePolicy reads one of the three words. Anything else is an
// error: a typo that read as "any" would drop the refusal it was written for.
func ParseDataRoutePolicy(s string) (DataRoutePolicy, error) {
	for _, p := range []DataRoutePolicy{DataRoutesAny, DataRoutesNoDirect, DataRoutesNoSplice} {
		if s == p.String() {
			return p, nil
		}
	}
	return DataRoutePolicy{}, fmt.Errorf("%q, want any, no-direct or no-splice", s)
}

// DataRoutes is the setting this configuration carries.
func (r *RunnerConfig) DataRoutes() DataRoutePolicy {
	return DataRoutePolicy{RefuseDirect: r.RefuseDirect(), RefuseSplice: r.RefuseSplice()}
}

// SetDataRoutes writes the setting and says this runner has one.
func (r *RunnerConfig) SetDataRoutes(p DataRoutePolicy) {
	r.SetRefuseDirect(p.RefuseDirect)
	r.SetRefuseSplice(p.RefuseSplice)
	r.SetDataRoutesKnown(true)
}

// DataRoutes is the setting this row carries; known is false for a runner from
// before it, which takes splice, and forwarded and direct for files.
func (r *RunnerInfo) DataRoutes() (p DataRoutePolicy, known bool) {
	return DataRoutePolicy{RefuseDirect: r.RefuseDirect(), RefuseSplice: r.RefuseSplice()}, r.DataRoutesKnown()
}

// DataRoutes is the setting a set_data_routes edit asks for.
func (r *RootsEdit) DataRoutes() DataRoutePolicy {
	return DataRoutePolicy{RefuseDirect: r.RefuseDirect(), RefuseSplice: r.RefuseSplice()}
}

// SetDataRoutes writes the setting a set_data_routes edit asks for.
func (r *RootsEdit) SetDataRoutes(p DataRoutePolicy) {
	r.SetRefuseDirect(p.RefuseDirect)
	r.SetRefuseSplice(p.RefuseSplice)
}

// WriteForwardStreamHead starts a stream on a port forward's own data-plane
// connection. It goes out at once, before the forwarded connection has said
// anything: until something does, the other end does not know of the stream,
// and a protocol whose server speaks first would wait forever.
func WriteForwardStreamHead(w io.Writer, forwardID uint64) error {
	h := ForwardStreamHead{ForwardId: forwardID}
	b, err := h.Append(nil)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// ReadForwardStreamHead reads one and checks that it names forwardID.
func ReadForwardStreamHead(r io.Reader, forwardID uint64) error {
	b := make([]byte, ForwardStreamHeadSize)
	if _, err := io.ReadFull(r, b); err != nil {
		return fmt.Errorf("forward stream head: %w", err)
	}
	var h ForwardStreamHead
	if err := h.DecodeExact(b); err != nil {
		return fmt.Errorf("forward stream head: %w", err)
	}
	if h.ForwardId != forwardID {
		return fmt.Errorf("forward stream head: names forward %d, this connection carries %d", h.ForwardId, forwardID)
	}
	return nil
}
