//go:build unix && !linux && !darwin

package systemtrust

func renameNoReplace(from, to string) error { return renameIfAbsent(from, to) }
