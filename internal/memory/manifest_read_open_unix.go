//go:build !windows

package memory

import (
	"os"
	"syscall"
)

// manifestReadOpenFlags are the flags ReadBackupManifest opens a manifest with:
// O_NONBLOCK keeps a FIFO from blocking the open, so it reaches the regular-file
// check and is refused. There is deliberately no O_NOFOLLOW, because a symlinked manifest is an ordinary
// setup and the check is made on what the link names. O_NONBLOCK changes nothing
// for a regular file.
const manifestReadOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK
