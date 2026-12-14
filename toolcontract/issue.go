package toolcontract

// IssueCode names one kind of problem in a report. A code is stable: the CLI,
// an MDM script and the fleet view compare it, so a tool never changes what a
// code means. A tool can add a code of its own. A code that more than one
// tool or package sends is in this registry, so that every sender spells it
// the same way.
type IssueCode string

// The issue codes that several tools and dry send.
const (
	// IssueConfigLocked: a lock in the shared managed file refused a value
	// from the cloud, from an environment variable or from a flag.
	IssueConfigLocked IssueCode = "CONFIG_LOCKED"

	// IssueConfigConflict: more than one managed source is present. The
	// first source applies, and the others do not.
	IssueConfigConflict IssueCode = "CONFIG_CONFLICT"

	// IssueShadowedUserCloudFile: a user cloud file is present on a managed
	// endpoint. No tool reads it there.
	IssueShadowedUserCloudFile IssueCode = "SHADOWED_USER_CLOUD_FILE"

	// IssueUserCredentialIgnored: a tool found a credential of the user on a
	// managed endpoint and did not use it.
	IssueUserCredentialIgnored IssueCode = "USER_CREDENTIAL_IGNORED"

	// IssueLockWithoutValue: the shared managed file locks a contract path,
	// and the tool managed file sets none of the keys that the tool binds to
	// the path. The tool keeps the default value of those keys.
	IssueLockWithoutValue IssueCode = "LOCK_WITHOUT_VALUE"

	// IssueUnsupportedValue: a config value is valid, but this version does
	// not know it. The entry that holds the value does nothing, except a lock
	// entry: a lock with an effect or a path that this version does not know
	// still locks its whole path, so a newer file never loosens a lock.
	IssueUnsupportedValue IssueCode = "UNSUPPORTED_VALUE"

	// IssueIgnoredKey: the user cloud file sets a key that only the shared
	// managed file may set, or a key with a value that is not valid, such as
	// a wrong type or a malformed tenant. The tools ignore the key, except
	// cloud.tenant, which decides the mode as cloud.ReadUserCloudFile reads it.
	IssueIgnoredKey IssueCode = "IGNORED_KEY"
)

// IssueCodes returns the codes of the registry, in a fixed order.
func IssueCodes() []IssueCode {
	return []IssueCode{
		IssueConfigLocked,
		IssueConfigConflict,
		IssueShadowedUserCloudFile,
		IssueUserCredentialIgnored,
		IssueLockWithoutValue,
		IssueUnsupportedValue,
		IssueIgnoredKey,
	}
}

// Issue is one problem in a report. Detail is text for a person. It never
// holds a secret or the value of a config key.
type Issue struct {
	Code   IssueCode `json:"code"`
	Detail string    `json:"detail,omitempty"`
}
