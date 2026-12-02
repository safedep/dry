//go:build !unix

package malysisbundle

import "github.com/gofrs/flock"

func newSyncLock(path string) *flock.Flock { return flock.New(path) }
