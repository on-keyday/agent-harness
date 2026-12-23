package hostgit

import (
	"bytes"
	"errors"
	"os/exec"
	"sync/atomic"
)

// Cmd is an *exec.Cmd whose start may go through the confinement of
// confine_linux.go. Every method of exec.Cmd that starts a process is
// redefined here, so none starts git around it.
type Cmd struct {
	*exec.Cmd
	// confined is false for RootCommand, whose config is the operator's.
	confined bool
	// limitReads and readable: see LimitReads.
	limitReads bool
	readable   []string
	// refused is the first command git was not let start, set before git
	// learns of it.
	refused atomic.Pointer[string]
	// listenerErr carries, once, why a confined start got no filter listener.
	listenerErr chan error
}

// Refused says, once git has ended, which command the confinement kept it from
// starting and how the operator can allow it; "" when there was none.
func (c *Cmd) Refused() string {
	cmd := c.refused.Load()
	if cmd == nil {
		return ""
	}
	return "the runner lets git start no other program, and refused: " + *cmd +
		" (" + unconfinedEnv + "=1 in the runner's environment allows it, for every repository)"
}

// LimitReads lets the git, and what it starts, open files only beneath dirs
// besides what git itself needs: its own program and libraries, and the host's
// git config with the files that config names. For a git that enters a
// repository the agent wrote (a nested one, by --subrepo or by
// --submodule=diff), whose core.worktree, `.git` file and
// objects/info/alternates may name any path of the host.
//
// It holds only where the confinement does (Confinement).
func (c *Cmd) LimitReads(dirs ...string) *Cmd {
	c.limitReads = true
	c.readable = append(c.readable, dirs...)
	return c
}

// Start is exec.Cmd.Start, confined where the host can.
func (c *Cmd) Start() error {
	if !c.confined || c.Cmd.Err != nil {
		return c.Cmd.Start()
	}
	return c.startConfined()
}

func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}

// Output is exec.Cmd.Output: stdout, with stderr in the ExitError when the
// caller did not take it.
func (c *Cmd) Output() ([]byte, error) {
	if c.Stdout != nil {
		return nil, errors.New("hostgit: Stdout already set")
	}
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	capture := c.Stderr == nil
	if capture {
		c.Stderr = &stderr
	}
	err := c.Run()
	var exit *exec.ExitError
	if capture && errors.As(err, &exit) {
		exit.Stderr = stderr.Bytes()
	}
	return stdout.Bytes(), err
}

func (c *Cmd) CombinedOutput() ([]byte, error) {
	if c.Stdout != nil || c.Stderr != nil {
		return nil, errors.New("hostgit: Stdout or Stderr already set")
	}
	var b bytes.Buffer
	c.Stdout, c.Stderr = &b, &b
	err := c.Run()
	return b.Bytes(), err
}
