//go:build !unix

package hosttools

import "os"

// preserveOwner is a no-op off Unix (the agent targets Linux).
func preserveOwner(tmp *os.File, existing os.FileInfo) {}
