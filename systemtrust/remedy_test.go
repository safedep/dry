package systemtrust

import (
	"fmt"
	"io/fs"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A user who cannot read the managed file needs read access, and a file that
// another account controls needs a new owner. The wrong text sends the user
// to the wrong fix.
func TestRemedyFollowsTheKindOfError(t *testing.T) {
	path := "/etc/safedep/cloud.yml"
	readFix, controlFix, notInRead := "chmod go+r", "Make root the owner of '/etc/safedep/cloud.yml'", "chown"
	if runtime.GOOS == "windows" {
		path = `C:\ProgramData\safedep\cloud.yml`
		readFix, controlFix, notInRead = `icacls "`+path+`" /grant`, "Make Administrators the owner of "+path, "owner"
	}

	tests := []struct {
		name       string
		err        error
		want       string
		wantAbsent string
	}{
		{
			name:       "an inspection that the OS refuses",
			err:        fmt.Errorf("failed to inspect %s: %w", path, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}),
			want:       readFix,
			wantAbsent: notInRead,
		},
		{
			name: "another account can change the file",
			err:  notControlled("%s lets its group write it", path),
			want: controlFix,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Remedy(path, tc.err)
			assert.Contains(t, got, tc.want)
			if tc.wantAbsent != "" {
				assert.NotContains(t, got, tc.wantAbsent)
			}
		})
	}
}
