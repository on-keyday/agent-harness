package cli

import (
	"encoding/hex"

	"github.com/on-keyday/agent-harness/runner/protocol"
)

// KeepOpenWarning holds the warning an ok open answered with, for the caller
// to take with TakeOpenWarning. Every open, native or wasm, goes through it.
func (c *Client) KeepOpenWarning(r *protocol.OpenInteractiveResponse) {
	if r.Status != protocol.OpenInteractiveStatus_Ok {
		return
	}
	id := hex.EncodeToString(r.TaskId.Id[:])
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.openWarnings, id) // an earlier open's, never taken
	if len(r.ErrorMsg) == 0 {
		return
	}
	if c.openWarnings == nil {
		c.openWarnings = map[string]string{}
	}
	c.openWarnings[id] = string(r.ErrorMsg)
}

// TakeOpenWarning is the warning the server gave with the last open of
// taskIDHex, "" for none, once. Only a task (or credential) that resumes
// another with a scope gets one: conditions it narrowed and cannot put back.
// Take it before looking at the open's error: a stream that failed to come up
// after the ok answer undoes nothing.
func (c *Client) TakeOpenWarning(taskIDHex string) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.openWarnings[taskIDHex]
	delete(c.openWarnings, taskIDHex)
	return w
}
