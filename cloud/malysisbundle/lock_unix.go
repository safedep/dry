//go:build unix

package malysisbundle

import (
	"os"
	"syscall"

	"github.com/gofrs/flock"
)

func newSyncLock(path string) *flock.Flock {
	// A special file must not block an open before the lock's context can
	// be checked. O_RDWR also supports write locks on AIX and Solaris.
	return flock.New(path, flock.SetFlag(os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK))
}
