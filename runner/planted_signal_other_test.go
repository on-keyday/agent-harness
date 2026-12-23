//go:build !unix

package runner

import "testing"

// plantedSignal: the planted command is a shell script, skipped here.
func plantedSignal(*testing.T) (string, func() bool) { return "", func() bool { return false } }
