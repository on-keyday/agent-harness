//go:build !linux || !(amd64 || arm64)

package hostgit

import (
	"log/slog"
	"runtime"
	"sync"
)

const noConfinement = "it needs Linux on amd64 or arm64 (Landlock and seccomp user notification)"

var warnOnce sync.Once

// Confinement: see confine_linux.go. There is none on this platform.
func Confinement() (exec, reads string) {
	warnOnce.Do(func() {
		slog.Warn(unconfinedWarning, "os", runtime.GOOS, "arch", runtime.GOARCH, "reason", noConfinement)
	})
	return noConfinement, noConfinement
}

func (c *Cmd) startConfined() error {
	Confinement()
	return c.Cmd.Start()
}
