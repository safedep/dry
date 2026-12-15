//go:build unix && !darwin

package systemtrust

import "os"

// The mode bits of Linux also mask a POSIX ACL, so the repair of the mode
// covers it.
func removeACL(*os.File) (bool, error) { return false, nil }

func hasACL(*os.File) (bool, error) { return false, nil }
