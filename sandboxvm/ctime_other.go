//go:build !linux

package sandboxvm

import "io/fs"

// ctimeNs: the guest and the rescue run on Linux only.
func ctimeNs(fs.FileInfo) int64 { return 0 }
