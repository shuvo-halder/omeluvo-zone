//go:build unix

package hosttools

import (
	"os"
	"syscall"
)

// preserveOwner chowns the temp file to the existing
// authorized_keys owner before the atomic rename, so replacing the
// file does not change ownership (the agent often runs as root
// while the file belongs to the login user; sshd StrictModes would
// reject a root-owned 0600 file in the user's ~/.ssh). Best effort:
// a failure leaves the agent's ownership, same as a fresh file.
func preserveOwner(tmp *os.File, existing os.FileInfo) {
	if st, ok := existing.Sys().(*syscall.Stat_t); ok {
		_ = tmp.Chown(int(st.Uid), int(st.Gid))
	}
}
