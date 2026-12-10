package endpointsync

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// managedEndpointIDFile asks the shell for the ProgramData folder. A user
// can set the PROGRAMDATA variable to a folder that the user owns.
func managedEndpointIDFile() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, windows.KF_FLAG_DEFAULT)
	if err != nil || dir == "" {
		dir = `C:\ProgramData`
	}
	return filepath.Join(dir, "safedep", "endpoint-id")
}
