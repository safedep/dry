package systemtrust

import (
	"errors"
	"fmt"
	"runtime"

	"golang.org/x/sys/windows"
)

// withBackupAndRestorePrivileges runs fn on one OS thread whose token has
// SeBackupPrivilege and SeRestorePrivilege enabled. With
// FILE_FLAG_BACKUP_SEMANTICS, the two privileges give READ_CONTROL and DELETE
// whatever the DACL grants:
// https://learn.microsoft.com/windows/win32/secauthz/privilege-constants
// The privileges apply to an impersonation token of a thread that only a new
// goroutine uses, so the caller never runs with them.
func withBackupAndRestorePrivileges(fn func() error) error {
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		result <- impersonateWithBackupAndRestore(fn)
	}()
	return <-result
}

// impersonateWithBackupAndRestore runs on a locked thread. It unlocks the
// thread only when the impersonation ended. Otherwise the goroutine exits
// with the thread locked, and Go ends the thread.
func impersonateWithBackupAndRestore(fn func() error) (err error) {
	if err := windows.ImpersonateSelf(windows.SecurityImpersonation); err != nil {
		runtime.UnlockOSThread()
		return fmt.Errorf("systemtrust: failed to impersonate the process token: %w", err)
	}
	defer func() {
		if revertErr := windows.RevertToSelf(); revertErr != nil {
			err = errors.Join(err, fmt.Errorf("systemtrust: failed to end the impersonation of the process token: %w", revertErr))
			return
		}
		runtime.UnlockOSThread()
	}()

	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_ADJUST_PRIVILEGES, true, &token); err != nil {
		return fmt.Errorf("systemtrust: failed to open the thread token: %w", err)
	}
	defer func() { _ = token.Close() }()
	for _, name := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		if err := enablePrivilege(token, name); err != nil {
			return err
		}
	}
	return fn()
}

// AdjustTokenPrivileges also succeeds when the token does not hold the
// privilege. The open in fn then fails with access denied.
func enablePrivilege(token windows.Token, name string) error {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("systemtrust: failed to enable %s: %w", name, err)
	}
	privileges := windows.Tokenprivileges{PrivilegeCount: 1}
	privileges.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	if err := windows.LookupPrivilegeValue(nil, namePtr, &privileges.Privileges[0].Luid); err != nil {
		return fmt.Errorf("systemtrust: failed to look up %s: %w", name, err)
	}
	if err := windows.AdjustTokenPrivileges(token, false, &privileges, 0, nil, nil); err != nil {
		return fmt.Errorf("systemtrust: failed to enable %s: %w", name, err)
	}
	return nil
}
