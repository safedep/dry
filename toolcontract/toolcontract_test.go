package toolcontract

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

// fullReport sets every field of Report.
var fullReport = Report{
	Schema:  ReportSchema,
	Tool:    "pmg",
	Result:  ResultPartial,
	Changed: ptr(true),
	State:   StateDegraded,
	Issues:  []Issue{{Code: IssueConfigLocked, Detail: "package_admission.cooldown.min_age is locked"}},
	Checks:  []Check{{Name: "shims.path_order", Category: "setup", Status: CheckFail, Message: "a user shim comes first", Fix: "safedep setup sync"}},
	Cloud: &Cloud{Enabled: ptr(true), Source: "/etc/safedep/cloud.yml", Tenant: "platform-eng.acme.safedep.io", Fetcher: FetcherDaemon,
		KeyStorage: "keychain", ApplyState: ApplyStateApplied, Revision: 52,
		Locks: []CloudLock{{Path: "package_admission.cooldown.min_age"}, {Path: "core.package_rules", Effect: "TRUST"}}},
	Updates: &Updates{SelfUpdate: SelfUpdateOff},
	Wrote: []Wrote{{Kind: WroteFile, Path: "/opt/safedep/pmg/shims/npm", Scope: ScopeSystem}, {Kind: WroteUnit, Name: "io.safedep.pmg", Scope: ScopeSystem},
		{Kind: WroteFile, Path: `\\server\share\pmg\config.yml`, Scope: ScopeSystem}},
	ToolData: json.RawMessage(`{"profile":"strict"}`),
}

var fullVersion = Version{Tool: "pmg", Version: "2.4.0", Commit: "8957dc6", OS: "darwin", Arch: "arm64", Contract: "safedep.tool/1", UseCases: []string{"packages"}}

var fullConfigShow = ConfigShow{
	File:        "/home/a/.config/pmg/config.yml",
	Directories: []Directory{{Kind: "config", Path: "/home/a/.config/pmg", Origin: "XDG_CONFIG_HOME"}},
	Keys: []ConfigKey{{
		Key: "cooldown.days", Value: json.Number("3"),
		Origin: Origin{Layer: LayerCloud, Source: "https://api.safedep.io", ContractPath: "package_admission.cooldown.min_age", Revision: 52},
		Locked: &Locked{By: LockedByLock, Source: "/etc/safedep/cloud.yml", ContractPath: "package_admission.cooldown.min_age"},
	}},
}

// The CLI decodes the output of each tool with these types and schemas. A
// field that the type writes and the schema does not know, or the reverse,
// breaks the CLI on the first tool that fills it.
func TestEachTypeRoundTripsThroughItsSchema(t *testing.T) {
	for _, tc := range []struct {
		kind Kind
		in   any
		out  func([]byte) (any, error)
	}{
		{KindReport, fullReport, func(b []byte) (any, error) { return DecodeReport(b) }},
		{KindVersion, fullVersion, func(b []byte) (any, error) { return DecodeVersion(b) }},
		{KindConfigShow, fullConfigShow, func(b []byte) (any, error) { return DecodeConfigShow(b) }},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			data, err := json.Marshal(tc.in)
			require.NoError(t, err)
			got, err := tc.out(data)
			require.NoError(t, err)
			assert.Equal(t, tc.in, got)
		})
	}
}

// Each JSON field of a type is in its schema, and each property of the
// schema is a field of the type.
func TestEachTypeNamesTheFieldsOfItsSchema(t *testing.T) {
	schema := func(k Kind) map[string]any {
		raw, err := SchemaJSON(k)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		return m
	}
	props := func(obj any, path ...string) []string {
		cur := obj
		for _, p := range path {
			cur = cur.(map[string]any)[p]
		}
		var keys []string
		for k := range cur.(map[string]any)["properties"].(map[string]any) {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return keys
	}
	fields := func(v any) []string {
		var keys []string
		rt := reflect.TypeOf(v)
		for i := range rt.NumField() {
			keys = append(keys, strings.Split(rt.Field(i).Tag.Get("json"), ",")[0])
		}
		slices.Sort(keys)
		return keys
	}
	report, version, show := schema(KindReport), schema(KindVersion), schema(KindConfigShow)

	assert.Equal(t, fields(Report{}), props(report))
	assert.Equal(t, fields(Issue{}), props(report, "$defs", "issue"))
	assert.Equal(t, fields(Check{}), props(report, "$defs", "check"))
	assert.Equal(t, fields(Cloud{}), props(report, "$defs", "cloud"))
	assert.Equal(t, fields(CloudLock{}), props(report, "$defs", "cloud", "properties", "locks", "items"))
	assert.Equal(t, fields(Updates{}), props(report, "properties", "updates"))
	assert.Equal(t, fields(Wrote{}), props(report, "$defs", "wrote"))
	assert.Equal(t, fields(Version{}), props(version))
	assert.Equal(t, fields(ConfigShow{}), props(show))
	assert.Equal(t, fields(Directory{}), props(show, "properties", "directories", "items"))
	assert.Equal(t, fields(ConfigKey{}), props(show, "properties", "keys", "items"))
	assert.Equal(t, fields(Origin{}), props(show, "properties", "keys", "items", "properties", "origin"))
	assert.Equal(t, fields(Locked{}), props(show, "properties", "keys", "items", "properties", "locked"))
}

// A tool adds fields within a major, and pmg keeps the keys that it already
// publishes, such as schema_version and health. An older CLI must still read
// the report of a newer tool.
func TestDecodeReportTakesTheFieldsOfANewerTool(t *testing.T) {
	data := []byte(`{
	  "schema": "safedep.tool.report/1", "schema_version": 2, "tool": "pmg", "state": "ok", "health": "protected",
	  "issues": [{"code": "SHADOW_COPY", "detail": "x", "tool": "pmg"}],
	  "checks": [{"name": "a", "category": "b", "status": "pass", "since": "2026-01-01"}],
	  "cloud": {"enabled": false, "apply_state": "DISABLED", "policy": {"state": "none"}},
	  "updates": {"self_update": "on", "latest": "2.5.0"},
	  "wrote": [{"kind": "agent", "name": "claude", "agent": "claude-code"}]
	}`)
	r, err := DecodeReport(data)
	require.NoError(t, err)
	assert.Equal(t, StateOK, r.State)
	assert.Equal(t, IssueCode("SHADOW_COPY"), r.Issues[0].Code)
	assert.Equal(t, SelfUpdateOn, r.Updates.SelfUpdate)
}

// A newer tool of the same major can add a value to state, result, a check
// status, the cloud fields, self_update or a wrote scope. An older CLI must
// still read the report, and exit by the documented rule: an unknown state
// or result exits with 1.
func TestDecodeReportTakesAValueThatANewerToolAdds(t *testing.T) {
	status, err := DecodeReport([]byte(`{"schema":"safedep.tool.report/1","tool":"pmg","state":"frozen","issues":[],
	  "checks":[{"name":"a","category":"b","status":"skipped"}],
	  "cloud":{"fetcher":"agent","apply_state":"PENDING"},
	  "updates":{"self_update":"scheduled"},
	  "wrote":[{"kind":"file","path":"/etc/pmg.yml","scope":"machine"}]}`))
	require.NoError(t, err)
	assert.Equal(t, State("frozen"), status.State)
	assert.Equal(t, ExitFailed, status.State.ExitCode())
	assert.Equal(t, CheckStatus("skipped"), status.Checks[0].Status)
	assert.Equal(t, Fetcher("agent"), status.Cloud.Fetcher)
	assert.Equal(t, ApplyState("PENDING"), status.Cloud.ApplyState)
	assert.Equal(t, SelfUpdate("scheduled"), status.Updates.SelfUpdate)
	assert.Equal(t, Scope("machine"), status.Wrote[0].Scope)

	setup, err := DecodeReport([]byte(`{"schema":"safedep.tool.report/1","tool":"pmg","result":"rolled_back","changed":true,"issues":[]}`))
	require.NoError(t, err)
	assert.Equal(t, Result("rolled_back"), setup.Result)
	assert.Equal(t, ExitFailed, setup.Result.ExitCode())
}

// No cloud field is required, so a tool can leave out enabled. A reader that
// decodes the report and writes it again must not add "enabled": false, or
// the CLI tells the next reader that the cloud link is off.
func TestReportDoesNotAddACloudFieldThatTheToolLeftOut(t *testing.T) {
	r, err := DecodeReport([]byte(`{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"cloud":{"tenant":"a.b.c"}}`))
	require.NoError(t, err)
	assert.Nil(t, r.Cloud.Enabled)

	data, err := json.Marshal(r)
	require.NoError(t, err)
	var out struct {
		Cloud map[string]any `json:"cloud"`
	}
	require.NoError(t, json.Unmarshal(data, &out))
	assert.Equal(t, map[string]any{"tenant": "a.b.c"}, out.Cloud)
}

// The CLI acts on the fields that it knows, so a wrong value there must fail
// the decode and not pass as a zero value.
func TestDecodeReportRefusesABrokenReport(t *testing.T) {
	for name, data := range map[string]string{
		"no issues":                               `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok"}`,
		"null issues":                             `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":null}`,
		"another schema":                          `{"schema":"safedep.tool.report/2","tool":"pmg","state":"ok","issues":[]}`,
		"no result and no state":                  `{"schema":"safedep.tool.report/1","tool":"pmg","issues":[]}`,
		"a result with no changed":                `{"schema":"safedep.tool.report/1","tool":"pmg","result":"ok","issues":[]}`,
		"a state that is not a name":              `{"schema":"safedep.tool.report/1","tool":"pmg","state":"OK","issues":[]}`,
		"an empty result":                         `{"schema":"safedep.tool.report/1","tool":"pmg","result":"","changed":true,"issues":[]}`,
		"an apply state in lower case":            `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"cloud":{"apply_state":"applied"}}`,
		"an issue code in lower":                  `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[{"code":"locked"}]}`,
		"a check with no status":                  `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"checks":[{"name":"a","category":"b"}]}`,
		"a relative path in wrote":                `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"file","path":"shims/npm"}]}`,
		"a wrote entry with no key":               `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"file"}]}`,
		"a wrote file with a name and no path":    `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"file","name":"npm"}]}`,
		"a wrote directory with no path":          `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"directory","name":"shims"}]}`,
		"a UNC path with no share":                `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"file","path":"\\\\server"}]}`,
		"a key twice":                             `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","state":"broken","issues":[]}`,
		"two documents":                           `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[]} {}`,
		"not JSON":                                `state: ok`,
		"a field name in another case":            `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrotE":[{}]}`,
		"a field name in another case in a check": `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"checks":[{"name":"a","category":"b","status":"pass","STATUS":"fail"}]}`,
		"a field name with a long s":              `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"\u017ftate":"bad"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeReport([]byte(data))
			assert.ErrorIs(t, err, ErrInvalidOutput)
			assert.ErrorContains(t, err, "contract: report: ", "the error names the output")
		})
	}
}

// pmg prints its status report with keys that it published before the
// contract: schema_version, health, a cloud object with policy, and checks
// with the status off. Once it adds schema, tool, state and issues, the CLI
// must read the report, so pmg keeps its keys in place.
func TestDecodeReportTakesTheStatusReportOfPmg(t *testing.T) {
	data := []byte(`{
	  "schema": "safedep.tool.report/1", "tool": "pmg", "state": "degraded", "issues": [],
	  "schema_version": 1, "version": "2.4.0", "commit": "8957dc6", "health": "degraded", "protected": true,
	  "config": {"path": "/etc/safedep/pmg/config.yml", "source": "global_locked", "proxy_install_only": false},
	  "security": {"trusted_packages": [], "telemetry": true, "event_logging": true},
	  "shell_integration": {"shell": "zsh", "aliases": true, "shims_in_path": true,
	    "user_shims": {"installed": false}, "system_shims": {"installed": true, "dir": "/opt/safedep/pmg/shims"}},
	  "layers": {"threat_intel": true, "cooldown": {"enabled": true, "days": 7},
	    "sandbox": {"enabled": false, "driver": "", "ready": false, "enforce_always": false},
	    "ca": {"trusted": true, "scope": "system", "installed": true},
	    "proxy": {"running": false, "registries": [{"name": "npmjs", "ecosystem": "npm"}]}},
	  "cloud": {"enabled": true, "endpoint_id": "ep_1", "credentials": "keychain",
	    "policy": {"enabled": true, "state": "APPLIED", "revision": 52, "block_entries": 1, "trust_entries": 0,
	      "keys": [{"key": "cooldown.days", "path": "package_admission.cooldown.min_age"}]}},
	  "checks": [{"name": "ca.trusted", "category": "proxy", "status": "off", "message": "Not checked"},
	    {"name": "shims.path_order", "category": "shell", "status": "warn", "fix": "safedep setup sync"}]
	}`)
	r, err := DecodeReport(data)
	require.NoError(t, err)
	assert.Equal(t, StateDegraded, r.State)
	require.NotNil(t, r.Cloud.Enabled)
	assert.True(t, *r.Cloud.Enabled)
	assert.Equal(t, CheckOff, r.Checks[0].Status)
}

// An object that a tool owns can hold a key that differs from a field name
// of the contract only in case. Only an object that decodes into a struct of
// the contract refuses such a key.
func TestDecodeReportTakesAnyKeyInAnObjectOfTheTool(t *testing.T) {
	data := []byte(`{"schema":"safedep.tool.report/1","tool":"gryph","state":"ok","issues":[],
	  "profile":{"Name":"strict","State":"x"},"tool_data":{"Wrote":[1],"Issues":{"Code":2}},
	  "cloud":{"policy":{"Enabled":true}}}`)
	_, err := DecodeReport(data)
	assert.NoError(t, err)
}

// A tool builds its output from these types. A nil list must write [], or
// the output of a tool with no issue fails the schema that the CLI checks.
func TestNilListsWriteAnEmptyList(t *testing.T) {
	for kind, v := range map[Kind]any{
		KindReport:     Report{Schema: ReportSchema, Tool: "pmg", State: StateOK},
		KindVersion:    Version{Tool: "pmg", Version: "1.0.0", OS: "linux", Arch: "amd64"},
		KindConfigShow: ConfigShow{},
	} {
		data, err := json.Marshal(v)
		require.NoError(t, err)
		assert.NoError(t, Validate(kind, data), string(data))
	}
}

// The CLI reports the version of a binary from before the contract as
// legacy, so DecodeVersion must take its output with only tool and version.
// A binary that names a contract must give each field of the contract. A
// decoded legacy version must also pass the schema when a reader writes it
// again.
func TestDecodeVersionTakesALegacyBinaryAndRefusesAContractWithoutItsFields(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		ok         bool
	}{
		{"legacy", `{"tool":"pmg","version":"2.3.0"}`, true},
		{"legacy with an empty contract", `{"tool":"pmg","version":"2.3.0","contract":""}`, true},
		{"legacy with no version", `{"tool":"pmg"}`, false},
		{"a contract with no os", `{"tool":"pmg","version":"2.4.0","contract":"safedep.tool/1","arch":"arm64","use_cases":[]}`, false},
		{"a contract with no arch", `{"tool":"pmg","version":"2.4.0","contract":"safedep.tool/1","os":"linux","use_cases":[]}`, false},
		{"a contract with no use cases", `{"tool":"pmg","version":"2.4.0","contract":"safedep.tool/1","os":"linux","arch":"arm64"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := DecodeVersion([]byte(tc.data))
			if !tc.ok {
				assert.ErrorIs(t, err, ErrInvalidOutput)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "pmg", v.Tool)
			data, err := json.Marshal(v)
			require.NoError(t, err)
			assert.NoError(t, Validate(KindVersion, data), string(data))
		})
	}
}

// The config show example of the design decodes: a tool can leave out its
// folders, and a lock of cloud.yml shows as "lock".
func TestDecodeConfigShowTakesTheExampleOfTheDesign(t *testing.T) {
	data := []byte(`{ "file": "/etc/safedep/pmg/config.yml",
	  "keys": [
	    { "key": "dependency_cooldown.days", "value": 14,
	      "origin": { "layer": "managed", "source": "/etc/safedep/pmg/config.yml" },
	      "locked": { "by": "lock", "source": "/etc/safedep/cloud.yml",
	                  "contract_path": "package_admission.cooldown.min_age" } } ] }`)
	c, err := DecodeConfigShow(data)
	require.NoError(t, err)
	assert.Equal(t, LockedByLock, c.Keys[0].Locked.By)
	assert.Equal(t, json.Number("14"), c.Keys[0].Value)
}

// A key such as a revision or a size can hold an integer above 2^53. A
// float64 rounds it, and the CLI would show and compare another value.
func TestDecodeConfigShowKeepsEachDigitOfALargeInteger(t *testing.T) {
	c, err := DecodeConfigShow([]byte(`{"keys":[{"key":"k","value":9007199254740993,"origin":{"layer":"default"}}]}`))
	require.NoError(t, err)
	assert.Equal(t, json.Number("9007199254740993"), c.Keys[0].Value)
}

// The status command exits by its state, as the compliance values of the
// CLI do, so a script of an MDM can read the exit code alone.
func TestStateExitCode(t *testing.T) {
	for s, want := range map[State]int{StateOK: 0, StateDegraded: 10, StateBroken: 1, StateNotSetUp: 1, "unknown": 1} {
		assert.Equal(t, want, s.ExitCode(), s)
	}
}

// The fixed commands use the published exit codes, and a script of IT reads
// them. not_supported changed nothing, so it exits as a refusal.
func TestResultExitCode(t *testing.T) {
	for r, want := range map[Result]int{
		ResultOK: 0, ResultFailed: 1, ResultInvalidInput: 3, ResultPartial: 10, ResultNotSupported: 3, "unknown": 1,
	} {
		assert.Equal(t, want, r.ExitCode(), r)
	}
}

// A binary with no contract is legacy, and the CLI does not set it up. A
// contract of another name or form must not pass as legacy, or the CLI
// skips a binary that it must refuse.
func TestParseContract(t *testing.T) {
	for in, want := range map[string]Contract{"": {}, "safedep.tool/1": {Major: 1}, "safedep.tool/2": {Major: 2}} {
		got, err := ParseContract(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"safedep.tool", "safedep.tool/0", "safedep.tool/01", "safedep.tool/v1", "other/1", " safedep.tool/1", "safedep.tool/1.0"} {
		_, err := ParseContract(in)
		assert.Error(t, err, in)
	}
	assert.True(t, Contract{}.Legacy())
	assert.False(t, Contract{}.Supported())
	assert.True(t, Contract{Major: 1}.Supported())
	assert.False(t, Contract{Major: 2}.Supported(), "a newer major than the CLI knows")
	assert.Equal(t, "safedep.tool/1", Contract{Major: 1}.String())
}

// Every sender of a shared code spells it one way, and the schema of the
// report takes it.
func TestIssueCodesAreUniqueAndValid(t *testing.T) {
	codes := IssueCodes()
	pattern := regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	seen := map[IssueCode]bool{}
	for _, c := range codes {
		assert.False(t, seen[c], c)
		seen[c] = true
		assert.Regexp(t, pattern, string(c))
	}
	assert.Contains(t, codes, IssueLockWithoutValue)
}

// The CLI decodes the output of a tool binary, which can be broken or
// hostile. No input may panic the CLI, and a report that decodes must keep
// its fields through a write and a read.
func FuzzDecodeReport(f *testing.F) {
	data, err := json.Marshal(fullReport)
	require.NoError(f, err)
	f.Add(data)
	f.Add([]byte(`{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[]}`))
	f.Add([]byte(`{"schema":"safedep.tool.report/1","tool":"pmg","result":"ok","changed":false,"issues":[],"x":{"y":[1,2]}}`))
	f.Add([]byte(`{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","state":"ok","issues":[]}`))
	f.Add([]byte(`[]`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := DecodeReport(data)
		if err != nil {
			return
		}
		out, err := json.Marshal(r)
		require.NoError(t, err)
		again, err := DecodeReport(out)
		require.NoError(t, err)
		out2, err := json.Marshal(again)
		require.NoError(t, err)
		assert.JSONEq(t, string(out), string(out2))
	})
}
