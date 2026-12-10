package managedpath

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// dir asks the shell for the ProgramData folder. A user can set the
// PROGRAMDATA variable to a folder that the user owns.
func dir() string {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil || root == "" {
		root = `C:\ProgramData`
	}
	return filepath.Join(root, "safedep")
}
