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
	Cloud: &Cloud{Enabled: true, Source: "/etc/safedep/cloud.yml", Tenant: "platform-eng.acme.safedep.io", Fetcher: "daemon",
		KeyStorage: "keychain", ApplyState: ApplyStateApplied, Revision: 52},
	Updates:  &Updates{SelfUpdate: "off"},
	Wrote:    []Wrote{{Kind: WroteFile, Path: "/opt/safedep/pmg/shims/npm", Scope: "system"}, {Kind: WroteUnit, Name: "io.safedep.pmg", Scope: "system"}},
	ToolData: json.RawMessage(`{"profile":"strict"}`),
}

var fullVersion = Version{Tool: "pmg", Version: "2.4.0", Commit: "8957dc6", OS: "darwin", Arch: "arm64", Contract: "safedep.tool/1", UseCases: []string{"packages"}}

var fullConfigShow = ConfigShow{
	File:        "/home/a/.config/pmg/config.yml",
	Directories: []Directory{{Kind: "config", Path: "/home/a/.config/pmg", Origin: "XDG_CONFIG_HOME"}},
	Keys: []ConfigKey{{
		Key: "cooldown.days", Value: float64(3),
		Origin: Origin{Layer: LayerCloud, Source: "https://api.safedep.io", ContractPath: "package_admission.cooldown.min_age", Revision: 52},
		Locked: &Locked{By: LayerSharedManaged, Source: "/etc/safedep/cloud.yml", ContractPath: "package_admission.cooldown.min_age"},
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
	assert.Equal(t, "on", r.Updates.SelfUpdate)
}

// The CLI acts on the fields that it knows, so a wrong value there must fail
// the decode and not pass as a zero value.
func TestDecodeReportRefusesABrokenReport(t *testing.T) {
	for name, data := range map[string]string{
		"no issues":                    `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok"}`,
		"null issues":                  `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":null}`,
		"another schema":               `{"schema":"safedep.tool.report/2","tool":"pmg","state":"ok","issues":[]}`,
		"no result and no state":       `{"schema":"safedep.tool.report/1","tool":"pmg","issues":[]}`,
		"a result with no changed":     `{"schema":"safedep.tool.report/1","tool":"pmg","result":"ok","issues":[]}`,
		"an unknown state":             `{"schema":"safedep.tool.report/1","tool":"pmg","state":"fine","issues":[]}`,
		"an unknown result":            `{"schema":"safedep.tool.report/1","tool":"pmg","result":"done","changed":true,"issues":[]}`,
		"an issue code in lower":       `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[{"code":"locked"}]}`,
		"a check with no status":       `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"checks":[{"name":"a","category":"b"}]}`,
		"a relative path in wrote":     `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"file","path":"shims/npm"}]}`,
		"a wrote entry with no key":    `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrote":[{"kind":"file"}]}`,
		"a key twice":                  `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","state":"broken","issues":[]}`,
		"two documents":                `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[]} {}`,
		"not JSON":                     `state: ok`,
		"a field name in another case": `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"wrotE":[{}]}`,
		"a field name with a long s":   `{"schema":"safedep.tool.report/1","tool":"pmg","state":"ok","issues":[],"\u017ftate":"bad"}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeReport([]byte(data))
			assert.ErrorIs(t, err, ErrInvalidOutput)
		})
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
