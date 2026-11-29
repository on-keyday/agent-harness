package gate

import "github.com/on-keyday/agent-harness/runner/protocol"

// Call is one request the Router admitted, handed to its kind's handler. Its
// embedded Principal is the handler's only way to check anything further; a
// Call exists only if the Router made it.
type Call[C Conn] struct {
	Principal
	conn      C
	req       *protocol.TaskControlRequest
	target    string
	hasTarget bool
}

func (c *Call[C]) Conn() C                           { return c.conn }
func (c *Call[C]) Req() *protocol.TaskControlRequest { return c.req }

// Target is the hex id of the task the Router admitted. It panics on a route
// whose target names no task: such a handler resolves its own.
func (c *Call[C]) Target() string {
	if !c.hasTarget {
		panic("gate: Target() on a route whose target names no task: " + c.req.Header.Kind.String())
	}
	return c.target
}
