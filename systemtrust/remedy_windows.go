package systemtrust

import "fmt"

func systemControlRemedy(path string) string {
	return fmt.Sprintf("Make Administrators the owner of %s and of its folder, "+
		"and let only Administrators and SYSTEM change them. The file and its folder must not be a link or a junction. "+
		"Or delete the file and its folder, and install them again from a terminal that runs as administrator", path)
}

func readAccessRemedy(path string) string {
	return fmt.Sprintf("Let every account read %s and traverse each folder above it. "+
		`For example, run icacls "%s" /grant *S-1-5-32-545:R on the file and icacls "<folder>" /grant *S-1-5-32-545:X on each folder`,
		path, path)
}
