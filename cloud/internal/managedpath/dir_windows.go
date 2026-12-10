package managedpath

import (
	"errors"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// dir asks the shell for the ProgramData folder. A user can set the
// PROGRAMDATA variable to a folder that the user owns. When the shell gives
// no folder, dir returns an error and does not guess C:\ProgramData.
func dir() (string, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", fmt.Errorf("cloud: failed to find the ProgramData folder: %w", err)
	}
	if root == "" {
		return "", errors.New("cloud: the shell gave an empty ProgramData folder")
	}
	return filepath.Join(root, "safedep"), nil
}
