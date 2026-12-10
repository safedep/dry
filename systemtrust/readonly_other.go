//go:build unix && !linux && !darwin

package systemtrust

func isReadOnlyMount(string) bool { return false }
