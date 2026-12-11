package toolcontract

import "encoding/json"

// ReportSchema is the value of Report.Schema.
const ReportSchema = "safedep.tool.report/1"

// Version is the output of "<tool> version -o json".
type Version struct {
	Tool    string `json:"tool"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	// Contract is the contract of the binary, such as "safedep.tool/1".
	// ParseContract reads it. It is empty for a legacy binary.
	Contract string `json:"contract,omitempty"`
	// UseCases are the endpoint use cases that the tool serves, such as
	// "packages".
	UseCases []string `json:"use_cases"`
}

// State is the state of a tool in a status report.
type State string

// The states of a status report.
const (
	StateOK       State = "ok"
	StateDegraded State = "degraded"
	StateBroken   State = "broken"
	// StateNotSetUp: the setup of the tool did not run for this account or
	// this machine.
	StateNotSetUp State = "not_set_up"
)

// Report is the output of the setup commands and of the status command, with
// the schema safedep.tool.report/1. A setup command fills Result and
// Changed. The status command fills State. Issues is never nil, so the JSON
// always has the list.
//
// A tool adds its own keys under ToolData. A key that a tool already
// publishes keeps its place: a reader takes an object with more properties
// than this type names.
type Report struct {
	Schema  string   `json:"schema"`
	Tool    string   `json:"tool"`
	Result  Result   `json:"result,omitempty"`
	Changed *bool    `json:"changed,omitempty"`
	State   State    `json:"state,omitempty"`
	Issues  []Issue  `json:"issues"`
	Checks  []Check  `json:"checks,omitempty"`
	Cloud   *Cloud   `json:"cloud,omitempty"`
	Updates *Updates `json:"updates,omitempty"`
	// Wrote names every file, unit, account and agent entry that the setup
	// of the tool owns. The tamper check and the uninstall check of the CLI
	// read it, so the CLI hard-codes no path of a tool. A second setup
	// install that changes nothing lists the same entries.
	Wrote    []Wrote         `json:"wrote,omitempty"`
	ToolData json.RawMessage `json:"tool_data,omitempty"`
}

// CheckStatus is the result of one check.
type CheckStatus string

// The results of a check.
const (
	CheckPass CheckStatus = "pass"
	CheckWarn CheckStatus = "warn"
	CheckFail CheckStatus = "fail"
)

// Check is one check of a status report.
type Check struct {
	Name     string      `json:"name"`
	Category string      `json:"category"`
	Status   CheckStatus `json:"status"`
	Message  string      `json:"message,omitempty"`
	// Fix is the command or the step that fixes a check that does not pass.
	Fix string `json:"fix,omitempty"`
}

// The apply states of the cloud policy of a tool.
const (
	ApplyStateApplied  = "APPLIED"
	ApplyStateStale    = "STALE"
	ApplyStateRejected = "REJECTED"
	ApplyStateDisabled = "DISABLED"
	ApplyStateNone     = "NONE"
)

// Cloud is the cloud link of a tool in a status report.
type Cloud struct {
	// Enabled reports whether the tool links to SafeDep Cloud.
	Enabled bool `json:"enabled"`
	// Source is the file that decides the link, such as the shared
	// managed file.
	Source string `json:"source,omitempty"`
	Tenant string `json:"tenant,omitempty"`
	// Fetcher is "daemon" or "tool": who fetches the policy.
	Fetcher string `json:"fetcher,omitempty"`
	// KeyStorage is the key storage of the user cloud file, in user mode.
	KeyStorage string `json:"key_storage,omitempty"`
	// ApplyState is one of the ApplyState values.
	ApplyState string `json:"apply_state"`
	// Revision is the revision of the policy that the tool applies. It is 0
	// when the tool applies none.
	Revision uint64 `json:"revision,omitempty"`
}

// Updates is the update state of a tool in a status report.
type Updates struct {
	// SelfUpdate is "on" when the tool runs its own update check and
	// notice, and "off" when it does not, such as on a managed endpoint.
	SelfUpdate string `json:"self_update"`
}

// The kinds of Wrote.
const (
	WroteFile      = "file"
	WroteDirectory = "directory"
	WroteUnit      = "unit"
	WroteAccount   = "account"
	WroteAgent     = "agent"
)

// Wrote is one entry that the setup of a tool owns.
type Wrote struct {
	// Kind is one of the Wrote kinds. A tool can add a kind.
	Kind string `json:"kind"`
	// Path is the absolute path of a file or a directory.
	Path string `json:"path,omitempty"`
	// Name names an entry with no path, such as a unit or an account.
	Name string `json:"name,omitempty"`
	// Scope is "system" for an entry of setup install --system, and "user"
	// for an entry of the setup of the user.
	Scope string `json:"scope,omitempty"`
}

// ConfigShow is the output of "<tool> config show --origin -o json". The
// CLI renders it for "safedep config show <tool>".
type ConfigShow struct {
	// File is the config file of the user that the tool reads, if any.
	File        string      `json:"file,omitempty"`
	Directories []Directory `json:"directories"`
	Keys        []ConfigKey `json:"keys"`
}

// Directory is one folder of the tool and the rule that chose it.
type Directory struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Origin string `json:"origin,omitempty"`
}

// ConfigKey is one key of the effective config of a tool.
type ConfigKey struct {
	Key    string  `json:"key"`
	Value  any     `json:"value"`
	Origin Origin  `json:"origin"`
	Locked *Locked `json:"locked,omitempty"`
}

// The layers of Origin.Layer that the tools share. A tool can name another
// layer.
const (
	LayerDefault       = "default"
	LayerPreset        = "preset"
	LayerManaged       = "managed"
	LayerFile          = "file"
	LayerCloud         = "cloud"
	LayerSharedManaged = "shared_managed"
	LayerEnv           = "env"
	LayerFlag          = "flag"
)

// Origin is the layer and the source behind the value of a key.
type Origin struct {
	Layer string `json:"layer"`
	// Source is the file, the variable or the flag of the value.
	Source string `json:"source,omitempty"`
	// ContractPath is the path of the policy contract that the key binds
	// to, for a value from the cloud.
	ContractPath string `json:"contract_path,omitempty"`
	// Revision is the revision of the policy of a value from the cloud.
	Revision uint64 `json:"revision,omitempty"`
}

// Locked says which lock keeps the value of a key.
type Locked struct {
	// By is the layer that holds the lock, such as shared_managed.
	By           string `json:"by"`
	Source       string `json:"source,omitempty"`
	ContractPath string `json:"contract_path,omitempty"`
}
