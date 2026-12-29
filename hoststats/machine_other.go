//go:build !linux && !windows

package hoststats

import "github.com/on-keyday/agent-harness/runner/protocol"

// Not read on macOS, the BSDs and js/wasm.
func readMachine() protocol.MachineKind { return protocol.MachineKind_Unknown }
