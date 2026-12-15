package managed

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"howett.net/plist"

	"github.com/safedep/dry/cloud"
	"github.com/safedep/dry/cloud/internal/smallfile"
	"github.com/safedep/dry/cloud/internal/usercloud"
	"github.com/safedep/dry/systemtrust"
	"github.com/safedep/dry/toolcontract"
)

// fullFile sets every key of version 1 of the shared managed file.
const fullFile = `# The shared managed file of the docs.
version: 1
min_cli_version: 1.8.0
cloud:
  enabled: true
  tenant: platform-eng.acme.safedep.io
  endpoint_url: https://api.safedep.io
  api_key_file: /etc/safedep/cloud/api-key
  stale_after: 7d
labels: { department: payments, deployment-kind: laptop, ring: canary, tier: 1 }
use_cases:
  packages: { enabled: true }
  inventory: { enabled: false }
tools:
  pmg:
    cloud: true
    setup: managed
  vet: { binary: /opt/acme/vet/bin/vet }
distribution:
  channel: stable
  suite: 26.11.412
network:
  proxy: http://proxy.acme.internal:3128
  ca_file: /etc/safedep/acme-tls-root.pem
support:
  contact: "#security-help on Slack"
  url: https://wiki.acme.dev/safedep
integrity:
  response: repair
lock:
  - { path: package_admission.cooldown.min_age }
  - { path: core.package_rules, effect: TRUST }
`

func ptr[T any](v T) *T { return &v }

// fullDocument is the content of fullFile.
var fullDocument = Document{
	Version:       1,
	MinCLIVersion: "1.8.0",
	Cloud: Cloud{
		Enabled:     ptr(true),
		Tenant:      "platform-eng.acme.safedep.io",
		EndpointURL: "https://api.safedep.io",
		APIKeyFile:  "/etc/safedep/cloud/api-key",
		StaleAfter:  "7d",
	},
	Labels:   map[string]string{"department": "payments", "deployment-kind": "laptop", "ring": "canary", "tier": "1"},
	UseCases: map[string]UseCase{"packages": {Enabled: ptr(true)}, "inventory": {Enabled: ptr(false)}},
	Tools: map[string]Tool{
		"pmg": {Cloud: ptr(true), Setup: SetupManaged},
		"vet": {Binary: "/opt/acme/vet/bin/vet"},
	},
	Distribution: Distribution{Channel: ChannelStable, Suite: "26.11.412"},
	Network:      Network{Proxy: "http://proxy.acme.internal:3128", CAFile: "/etc/safedep/acme-tls-root.pem"},
	Support:      Support{Contact: "#security-help on Slack", URL: "https://wiki.acme.dev/safedep"},
	Integrity:    Integrity{Response: ResponseRepair},
	Lock: []Lock{
		{Path: "package_admission.cooldown.min_age"},
		{Path: "core.package_rules", Effect: LockEffectTrust},
	},
}

// secret stands for a value that a person pasted into the file. No key
// pattern allows a space and "!", so no error may name it as a key either.
const secret = "Zq9 Secret!Value"

// loadShared writes content as the only managed source and loads it.
func loadShared(t *testing.T, name, content string) (Snapshot, string) {
	t.Helper()
	useUserConfigDir(t)
	path := filepath.Join(t.TempDir(), name)
	writeFile(t, path, content)
	useSources(t, path)
	return Load(), path
}

// IT writes the shared managed file by hand or with the deploy kit, and
// every tool reads it. A tool that reads a key wrong applies a setting that
// IT did not choose.
func TestLoadReadsEveryKeyOfTheSharedManagedFile(t *testing.T) {
	snap, path := loadShared(t, "cloud.yml", fullFile)

	require.NoError(t, snap.Err)
	assert.Equal(t, LoadedManaged, snap.Mode)
	assert.Equal(t, path, snap.Source)
	assert.Equal(t, fullDocument, snap.Document)
	assert.Empty(t, snap.Issues)
	assert.Empty(t, snap.UnknownKeys)
}

// An invalid value makes invalid_config, so that every tool drops the cloud
// layer and IT sees the fault. The error names the file, the line and the
// key, so IT finds the fault. It never quotes the value, because a person can
// paste an API key into the file, and status output and logs show the error.
func TestLoadRefusesAnInvalidValueWithTheLineAndTheKey(t *testing.T) {
	head := "version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n"
	tests := []struct {
		name     string
		content  string
		wantLine int
		wantKey  string
		reason   string
	}{
		{name: "a tenant with one label", content: "version: 1\ncloud:\n  tenant: " + secret + "\n", wantLine: 3, wantKey: "cloud.tenant", reason: "is not a tenant domain"},
		{name: "a tenant with two labels", content: "version: 1\ncloud:\n  tenant: acme.io\n", wantLine: 3, wantKey: "cloud.tenant", reason: "is not a tenant domain"},
		{name: "a tenant with an empty part", content: "version: 1\ncloud:\n  tenant: team..safedep.io\n", wantLine: 3, wantKey: "cloud.tenant", reason: "is not a tenant domain"},
		{name: "a tenant with a space", content: "version: 1\ncloud:\n  tenant: \"team.acme corp.safedep.io\"\n", wantLine: 3, wantKey: "cloud.tenant", reason: "is not a tenant domain"},
		{name: "no tenant with the cloud link on", content: "version: 1\nuse_cases: {packages: {enabled: true}}\n", wantKey: "cloud.tenant", reason: "is missing"},
		{name: "an endpoint URL with http", content: head + "  endpoint_url: http://api.safedep.io\n", wantLine: 4, wantKey: "cloud.endpoint_url", reason: "scheme https"},
		{name: "an endpoint URL with a password", content: head + "  endpoint_url: https://me:pw@api.safedep.io\n", wantLine: 4, wantKey: "cloud.endpoint_url", reason: "user or a password"},
		{name: "a relative API key file", content: head + "  api_key_file: cloud/api-key\n", wantLine: 4, wantKey: "cloud.api_key_file", reason: "absolute path"},
		{name: "a stale time that is not a duration", content: head + "  stale_after: 7 days\n", wantLine: 4, wantKey: "cloud.stale_after", reason: "must be a duration"},
		{name: "a stale time of 0", content: head + "  stale_after: 0h\n", wantLine: 4, wantKey: "cloud.stale_after", reason: "from 1h to 90d"},
		{name: "a stale time over 90 days", content: head + "  stale_after: 91d\n", wantLine: 4, wantKey: "cloud.stale_after", reason: "from 1h to 90d"},
		{name: "a stale time whose count overflows a duration", content: head + "  stale_after: 213505d\n", wantLine: 4, wantKey: "cloud.stale_after", reason: "must be a duration"},
		{name: "a stale time under 1 hour", content: head + "  stale_after: 59m\n", wantLine: 4, wantKey: "cloud.stale_after", reason: "from 1h to 90d"},
		{name: "a cloud switch that is not a boolean", content: "version: 1\ncloud:\n  enabled: \"yes\"\n", wantLine: 3, wantKey: "cloud.enabled", reason: "true or false"},
		{name: "a label value over 256 characters", content: head + "labels:\n  ring: " + strings.Repeat("a", 257) + "\n", wantLine: 5, wantKey: "labels.ring", reason: "longer than 256"},
		{name: "a label name that the API refuses", content: head + "labels:\n  \"" + secret + "\": x\n", wantLine: 5, wantKey: "labels.?", reason: "label name"},
		{name: "a label name over 75 characters", content: head + "labels:\n  " + strings.Repeat("n", 76) + ": x\n", wantLine: 5, wantKey: "labels.?", reason: "label name"},
		{name: "more labels than the check-in takes", content: head + "labels:\n" + manyLabels(31), wantLine: 4, wantKey: "labels", reason: "more than 30 labels"},
		{name: "a use case id with a capital", content: head + "use_cases:\n  Packages: {enabled: true}\n", wantLine: 5, wantKey: "use_cases.?", reason: "not a use case id"},
		{name: "a tool name with _", content: head + "tools:\n  my_tool: {cloud: true}\n", wantLine: 5, wantKey: "tools.my_tool", reason: "not a tool name"},
		{name: "a relative tool binary", content: head + "tools:\n  pmg: {binary: bin/pmg}\n", wantLine: 5, wantKey: "tools.pmg.binary", reason: "absolute path"},
		{name: "a relative CA file", content: head + "network:\n  ca_file: " + secret + "\n", wantLine: 5, wantKey: "network.ca_file", reason: "absolute path"},
		{name: "a proxy with a file scheme", content: head + "network:\n  proxy: file:///tmp/proxy\n", wantLine: 5, wantKey: "network.proxy", reason: "must be"},
		{name: "a suite that is not a version", content: head + "distribution:\n  suite: latest\n", wantLine: 5, wantKey: "distribution.suite", reason: "suite version"},
		{name: "a min CLI version that is not semver", content: "version: 1\nmin_cli_version: v1.8\n" + head[11:], wantLine: 2, wantKey: "min_cli_version", reason: "semantic version"},
		{name: "a lock path that is not a contract path", content: head + "lock:\n  - path: " + secret + "\n", wantLine: 5, wantKey: "lock[0].path", reason: "path of the policy contract"},
		{name: "a lock with no path", content: head + "lock:\n  - effect: TRUST\n", wantLine: 5, wantKey: "lock[0].path", reason: "is missing"},
		{name: "a key twice", content: head + "  tenant: platform-eng.acme.safedep.io\n", wantLine: 4, wantKey: "cloud.tenant", reason: "appears twice"},
		{name: "a YAML alias", content: head + "support: &tag {contact: x}\nnetwork: *tag\n", wantLine: 5, wantKey: "network", reason: "alias"},
		{name: "a map where a list goes", content: head + "lock: {path: core.package_rules}\n", wantLine: 4, wantKey: "lock", reason: "list of locks"},
		{name: "a deep nest", content: head + "extra:" + strings.Repeat(" {a:", 20) + " 1" + strings.Repeat("}", 20) + "\n", wantLine: 4, reason: "nested too deep"},
		{name: "a syntax fault", content: head + "network: [" + secret + "\n", wantLine: -1, reason: "is not valid YAML"},
		{name: "two documents", content: head + "---\nversion: 1\n", wantLine: 4, reason: "more than one YAML document"},
		{name: "no version", content: head[11:], wantKey: "version", reason: "is missing"},
		{name: "a document that is a list", content: "- " + secret + "\n", wantLine: 1, reason: "is not a map of keys"},
		{name: "an empty file", content: "", wantKey: "version", reason: "is missing"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap, path := loadShared(t, "cloud.yml", tc.content)

			assert.Equal(t, LoadedInvalidConfig, snap.Mode)
			assert.Equal(t, path, snap.Source)
			assert.Equal(t, Document{Cloud: Cloud{Enabled: ptr(false)}}, snap.Document, "the document says that the cloud link is off")
			require.ErrorIs(t, snap.Err, ErrInvalidConfig)
			assert.NotErrorIs(t, snap.Err, cloud.ErrInvalidUserCloudFile)
			var ce *ConfigError
			require.ErrorAs(t, snap.Err, &ce)
			assert.Equal(t, path, ce.Source)
			if tc.wantLine < 0 {
				assert.Positive(t, ce.Line, "the parser names a line")
			} else {
				assert.Equal(t, tc.wantLine, ce.Line)
			}
			if tc.wantKey != "" {
				assert.Equal(t, tc.wantKey, ce.Key)
			}
			assert.Contains(t, ce.Reason, tc.reason)
			assert.Contains(t, snap.Err.Error(), path)
			assert.NotContains(t, snap.Err.Error(), secret)
			assert.NotContains(t, snap.Err.Error(), strings.Repeat("a", 257))
		})
	}
}

// The server splits a tenant domain at its first two dots and keeps "_" in
// a slug. A rule of host names refuses a tenant that exists, and the tool
// then has no cloud link.
func TestLoadAcceptsEachFormOfATenantDomain(t *testing.T) {
	for _, tenant := range []string{
		"my_team.acme-com.safedep.io",
		"team.org.safedep.io",
		"Team.Org.example.com",
		strings.Repeat("t", 70) + ".org.safedep.io",
		"a.b.c",
	} {
		snap, _ := loadShared(t, "cloud.yml", "version: 1\ncloud:\n  tenant: "+tenant+"\n")
		require.NoError(t, snap.Err, tenant)
		assert.Equal(t, tenant, snap.Document.Cloud.Tenant)
		assert.NoError(t, validateSchema([]byte("version: 1\ncloud:\n  tenant: "+tenant+"\n")), tenant)
	}
	// The API counts characters, not bytes. A tenant of 253 characters with
	// letters of two bytes each is valid, and one more character is not.
	long := "a.b." + strings.Repeat("\u00e9", 249)
	snap, _ := loadShared(t, "cloud.yml", "version: 1\ncloud:\n  tenant: "+long+"\n")
	require.NoError(t, snap.Err)
	assert.NoError(t, validateSchema([]byte("version: 1\ncloud:\n  tenant: "+long+"\n")))
	_, err := parse("cloud.yml", []byte("version: 1\ncloud:\n  tenant: "+long+"\u00e9\n"), scopeManaged, true)
	assert.Error(t, err)
	assert.Error(t, validateSchema([]byte("version: 1\ncloud:\n  tenant: "+long+"\u00e9\n")))

	for _, tenant := range []string{"acme.io", "team..safedep.io", ".org.safedep.io", "team.org.safedep.io.", "team.org\u00a0x.io", "team.org\u200b.safedep.io"} {
		assert.Error(t, validateSchema([]byte("version: 1\ncloud:\n  tenant: \""+tenant+"\"\n")), tenant)
		_, err := parse("cloud.yml", []byte("version: 1\ncloud:\n  tenant: \""+tenant+"\"\n"), scopeManaged, true)
		assert.Error(t, err, tenant)
	}
}

// A person writes a date or a value with a YAML tag where a key takes text,
// and an editor that checks the file with the JSON Schema accepts it. A tool
// that refuses the file drops the cloud layer on the whole fleet. So the
// reader takes such a value as text where the schema does, and refuses it
// where the schema refuses it.
func TestLoadReadsADateOrABinaryValueAsTextWhereTheSchemaDoes(t *testing.T) {
	const tenant = "platform-eng.acme.safedep.io"
	head := "version: 1\ncloud:\n  tenant: " + tenant + "\n"
	tests := []struct {
		name    string
		content string
		want    Document // the zero Document when the schema and Load refuse the file
	}{
		{
			name: "a date as a label", content: head + "labels: {expiry: 2026-01-01}\n",
			want: Document{Version: 1, Cloud: Cloud{Tenant: tenant}, Labels: map[string]string{"expiry": "2026-01-01"}},
		},
		{
			name: "a tagged date as a label", content: head + "labels: {expiry: !!timestamp 2026-1-1}\n",
			want: Document{Version: 1, Cloud: Cloud{Tenant: tenant}, Labels: map[string]string{"expiry": "2026-1-1"}},
		},
		{
			name: "a time as a contact", content: head + "support: {contact: 2001-12-14t21:59:43.10-05:00}\n",
			want: Document{Version: 1, Cloud: Cloud{Tenant: tenant}, Support: Support{Contact: "2001-12-14t21:59:43.10-05:00"}},
		},
		{
			name: "a binary value as a contact", content: head + "support: {contact: !!binary aGVscGRlc2s=}\n",
			want: Document{Version: 1, Cloud: Cloud{Tenant: tenant}, Support: Support{Contact: "helpdesk"}},
		},
		{
			name: "a binary value as a tenant", content: "version: 1\ncloud: {tenant: !!binary YS5iLmM=}\n",
			want: Document{Version: 1, Cloud: Cloud{Tenant: "a.b.c"}},
		},
		{name: "a date where a key takes a string", content: head + "distribution: {suite: 2026-01-01}\n"},
		{name: "a tagged date that is not a date", content: head + "labels: {expiry: !!timestamp soon}\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			schemaErr := validateSchema([]byte(tc.content))
			snap, _ := loadShared(t, "cloud.yml", tc.content)

			if tc.want.Version == 0 {
				assert.Error(t, schemaErr)
				assert.ErrorIs(t, snap.Err, ErrInvalidConfig)
				return
			}
			require.NoError(t, schemaErr)
			require.NoError(t, snap.Err)
			assert.Equal(t, tc.want, snap.Document)
		})
	}

	// The YAML library writes a string that is not UTF-8 as a binary value.
	// It is no text, so Marshal refuses it before a tool reads it.
	_, err := Marshal(Document{Cloud: Cloud{Tenant: "platform-eng.acme.safedep.io"}, Labels: map[string]string{"ring": "\xff"}})
	var ce *ConfigError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "labels.ring", ce.Key)
	assert.Equal(t, "is not a text value", ce.Reason)
}

func manyLabels(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "  l%d: v\n", i)
	}
	return b.String()
}

// Version 1 of the file had an endpoint block with endpoint.asset_tag. A file
// that IT deployed with the block must keep its cloud link: the block is an
// unknown key now, not a fault that drops the cloud layer.
func TestLoadReadsTheEndpointBlockAsAnUnknownKey(t *testing.T) {
	snap, _ := loadShared(t, "cloud.yml", "version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\nendpoint:\n  asset_tag: x\n")

	require.NoError(t, snap.Err)
	assert.Equal(t, LoadedManaged, snap.Mode)
	assert.Equal(t, "platform-eng.acme.safedep.io", snap.Document.Cloud.Tenant)
	assert.Equal(t, []string{"endpoint"}, snap.UnknownKeys)
	assert.Empty(t, snap.Issues)
}

// A higher major can change what a key means, so every tool drops the cloud
// layer instead of applying the keys that it knows.
func TestLoadRefusesAHigherMajor(t *testing.T) {
	snap, _ := loadShared(t, "cloud.yml", "version: 2\ncloud:\n  tenant: platform-eng.acme.safedep.io\n")

	assert.Equal(t, LoadedInvalidConfig, snap.Mode)
	var ce *ConfigError
	require.ErrorAs(t, snap.Err, &ce)
	assert.Equal(t, ConfigError{Source: ce.Source, Line: 1, Key: "version", Reason: "is not 1. This version reads only version 1 of the file"}, *ce)
}

// IT keeps the file in MDM for years, and a newer file must work with an
// older tool. An unknown key is a warning that check-in carries, and an
// unknown value of an enumerated key turns off only its entry.
func TestLoadReadsAnUnknownKeyAndAnUnknownValueOfANewerFile(t *testing.T) {
	content := `version: 1
cloud:
  tenant: platform-eng.acme.safedep.io
  fetcher: daemon
modules: { scan_gate: { local: tighten_only } }
use_cases:
  packages: { enabled: true, agents: [claude] }
  scan: { enabled: true }
tools:
  pmg: { setup: image }
  gryph: { cloud: false }
distribution: { channel: edge, owner: package }
integrity: { response: alert }
allow_loosen: true
"` + secret + `": 1
a3f9c2e1b7d04a6f8e2c9b1d5f7a3e0c: 1
lock:
  - { path: package_admission.cooldown.min_age, allow_loosen: true }
  - { path: core.package_rules, effect: ALLOW }
  - { path: package_admission.cooldown.min_age, effect: "" }
  - { path: core.package_rules, effect: TRUST, future: true }
  - { path: core.package_rules, future: true, effect: TRUST }
  - { path: core.package_rules, effect: TRUST }
  - { path: core.other_rules, effect: TRUST }
  - { path: core.other_rules, effect: BLOCK }
`
	snap, _ := loadShared(t, "cloud.yml", content)

	require.NoError(t, snap.Err)
	assert.Equal(t, LoadedManaged, snap.Mode)
	assert.Equal(t, []string{"cloud.fetcher", "modules", "use_cases.packages.agents", "distribution.owner", "allow_loosen", "?", "?", "lock[0].allow_loosen", "lock[3].future", "lock[4].future"}, snap.UnknownKeys,
		"a key that is not a plain name shows as ?, so a pasted token never reaches the check-in")
	var unsupported []string
	for _, is := range snap.Issues {
		require.Equal(t, toolcontract.IssueUnsupportedValue, is.Code)
		unsupported = append(unsupported, strings.Fields(is.Detail)[0])
	}
	assert.Equal(t, []string{"tools.pmg.setup", "distribution.channel", "integrity.response", "lock[1].effect", "lock[6].effect", "lock[7].effect"}, unsupported)

	doc := snap.Document
	assert.Equal(t, "image", doc.ToolSetup("pmg"), "the caller sees the value and reports the tool as unsupported")
	assert.True(t, doc.UseCaseEnabled("scan"))
	assert.False(t, doc.ToolCloud("gryph"))
	assert.Equal(t, []Lock{
		{Path: "package_admission.cooldown.min_age"}, {Path: "core.package_rules"}, {Path: "package_admission.cooldown.min_age"},
		{Path: "core.package_rules"}, {Path: "core.package_rules"}, {Path: "core.package_rules", Effect: LockEffectTrust},
		{Path: "core.other_rules"}, {Path: "core.other_rules"},
	}, doc.Lock,
		"a lock entry with an unknown key, an unknown effect, an effect on another path or an empty effect still locks its whole path")
}

// The macOS profile and the YAML file carry one document. An MDM that sends
// the profile must get the same config as a script that writes the file, in
// the XML and in the binary form of a property list.
func TestLoadReadsTheProfileAsTheSameDocumentAsTheFile(t *testing.T) {
	tree := map[string]any{
		"version":         1,
		"min_cli_version": "1.8.0",
		"cloud": map[string]any{
			"enabled": true, "tenant": "platform-eng.acme.safedep.io", "endpoint_url": "https://api.safedep.io",
			"api_key_file": "/etc/safedep/cloud/api-key", "stale_after": "7d",
		},
		"labels":    map[string]any{"department": "payments", "deployment-kind": "laptop", "ring": "canary", "tier": 1},
		"use_cases": map[string]any{"packages": map[string]any{"enabled": true}, "inventory": map[string]any{"enabled": false}},
		"tools": map[string]any{
			"pmg": map[string]any{"cloud": true, "setup": "managed"},
			"vet": map[string]any{"binary": "/opt/acme/vet/bin/vet"},
		},
		"distribution": map[string]any{"channel": "stable", "suite": "26.11.412"},
		"network":      map[string]any{"proxy": "http://proxy.acme.internal:3128", "ca_file": "/etc/safedep/acme-tls-root.pem"},
		"support":      map[string]any{"contact": "#security-help on Slack", "url": "https://wiki.acme.dev/safedep"},
		"integrity":    map[string]any{"response": "repair"},
		"lock": []any{
			map[string]any{"path": "package_admission.cooldown.min_age"},
			map[string]any{"path": "core.package_rules", "effect": "TRUST"},
		},
	}
	for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
		t.Run(plist.FormatNames[format], func(t *testing.T) {
			data, err := plist.Marshal(tree, format)
			require.NoError(t, err)
			snap, _ := loadShared(t, "io.safedep.cloud.plist", string(data))

			require.NoError(t, snap.Err)
			assert.Equal(t, LoadedManaged, snap.Mode)
			assert.Equal(t, fullDocument, snap.Document)
		})
	}
}

// A property list has no lines. A fault names the key, and never the value.
func TestLoadNamesTheKeyOfAFaultInTheProfile(t *testing.T) {
	data, err := plist.Marshal(map[string]any{
		"version": 1,
		"cloud":   map[string]any{"tenant": "platform-eng.acme.safedep.io", "api_key_file": secret},
	}, plist.XMLFormat)
	require.NoError(t, err)
	snap, path := loadShared(t, "io.safedep.cloud.plist", string(data))

	var ce *ConfigError
	require.ErrorAs(t, snap.Err, &ce)
	assert.Equal(t, ConfigError{Source: path, Key: "cloud.api_key_file", Reason: "must be an absolute path"}, *ce)
	assert.NotContains(t, snap.Err.Error(), secret)

	// The OpenStep form is a text format that no MDM writes, and its parser
	// reads almost any text as a string.
	snap, _ = loadShared(t, "io.safedep.cloud.plist", `{ version = 1; }`)
	require.ErrorAs(t, snap.Err, &ce)
	assert.Equal(t, "is not an XML or a binary property list", ce.Reason)
}

// The plist library gives a key twice as its last value, and it copies an
// array for each reference to it. A profile with a key twice must fail as
// the YAML file does, and a file of a few hundred bytes must not expand to
// gigabytes of memory.
func TestLoadRefusesAProfileWithAKeyTwiceOrATreeThatExpands(t *testing.T) {
	str := plistString
	one := []byte{0x10, 0x01}
	tests := []struct {
		name    string
		data    []byte
		wantKey string
		reason  string
	}{
		{
			name:    "an XML key twice",
			data:    []byte(`<plist><dict><key>version</key><integer>1</integer><key>cloud</key><dict><key>tenant</key><string>a.b.c</string><key>tenant</key><string>x.y.z</string></dict></dict></plist>`),
			wantKey: "cloud.tenant",
			reason:  "appears twice",
		},
		{
			name:    "a binary key twice",
			data:    binaryPlist([][]byte{{0xD2, 1, 1, 2, 2}, str("version"), one}),
			wantKey: "version",
			reason:  "appears twice",
		},
		{name: "a binary array shared many times", data: plistBomb(), wantKey: "x", reason: "too many values"},
		{
			name:    "an XML array with more values than the limit",
			data:    []byte(`<plist><dict><key>version</key><integer>1</integer><key>x</key><array>` + strings.Repeat("<true/>", maxNodes) + `</array></dict></plist>`),
			wantKey: "x",
			reason:  "too many values",
		},
		{name: "a binary array that holds itself", data: binaryPlist([][]byte{{0xD1, 1, 2}, str("x"), {0xA1, 2}}), reason: "nested too deep"},
		{name: "binary string objects that overlap", data: overlappingStrings(false), wantKey: "x", reason: "too many values"},
		{name: "binary keys that overlap", data: overlappingStrings(true), wantKey: "x", reason: "too many values"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap, _ := loadShared(t, "io.safedep.cloud.plist", string(tc.data))

			var ce *ConfigError
			require.ErrorAs(t, snap.Err, &ce)
			assert.True(t, strings.HasPrefix(ce.Key, tc.wantKey), ce.Key)
			assert.Contains(t, ce.Reason, tc.reason)
		})
	}

	// CFPropertyList writes a string or a number once and refers to it
	// from each place, so a shared scalar is one value.
	snap, _ := loadShared(t, "io.safedep.cloud.plist", string(binaryPlist([][]byte{
		{0xD3, 1, 2, 8, 3, 4, 9}, str("version"), str("labels"), one, {0xD2, 5, 6, 7, 7}, str("ring"), str("tier"), str("x"),
		str("cloud"), {0xD1, 10, 11}, str("enabled"), {0x08},
	})))
	require.NoError(t, snap.Err)
	assert.Equal(t, map[string]string{"ring": "x", "tier": "x"}, snap.Document.Labels)
}

// plistBomb is a binary property list of about 100 bytes. Object 5 is an
// array that holds object 4 four times, object 6 holds object 5 four times,
// and so on. The 13 levels expand to 4^13 values.
func plistBomb() []byte {
	objects := [][]byte{{0xD2, 1, 2, 3, 17}, plistString("version"), plistString("x"), {0x10, 0x01}, plistString("a")}
	for i := byte(4); i < 17; i++ {
		objects = append(objects, []byte{0xA4, i, i, i, i})
	}
	return binaryPlist(objects)
}

// overlappingStrings is a binary property list of about 25 kB. Its 4000
// string objects of 200 UTF-16 letters each start at one offset, so the
// library decodes 1.6 MB of text. With keys true, each string is the key of
// a dictionary, else a value of an array. The tree holds fewer values than
// maxNodes.
func overlappingStrings(keys bool) []byte {
	const count, letters = 4000, 200
	u16 := func(v int) []byte { return []byte{byte(v >> 8), byte(v)} }
	str := append([]byte{0x6F, 0x10, letters}, bytes.Repeat([]byte{0, 'a'}, letters)...)
	// Objects: 0 the top dictionary, 1 "version", 2 the integer 1, 3 "x",
	// 4 the array, then count objects that the array holds, then the
	// strings when they are keys.
	top := append([]byte{0xD2}, slices.Concat(u16(1), u16(3), u16(2), u16(4))...)
	objects := [][]byte{top, plistString("version"), {0x10, 0x01}, plistString("x")}
	array := append([]byte{0xAF, 0x11}, u16(count)...)
	for i := range count {
		array = append(array, u16(5+i)...)
	}
	objects = append(objects, array)
	at := []int{0, 1, 2, 3, 4}
	for i := range count {
		if keys {
			objects = append(objects, append([]byte{0xD1}, slices.Concat(u16(5+count+i), u16(2))...))
			at = append(at, len(objects)-1)
		} else {
			at = append(at, len(objects))
		}
	}
	objects = append(objects, str)
	if keys {
		for range count {
			at = append(at, len(objects)-1)
		}
	}
	return wideBinaryPlist(objects, at)
}

// wideBinaryPlist writes a binary property list with two-byte offsets and
// references. Object i starts at the bytes of objects[at[i]], so two objects
// can share their bytes. Object 0 is the top object.
func wideBinaryPlist(objects [][]byte, at []int) []byte {
	out := []byte("bplist00")
	var starts []int
	for _, o := range objects {
		starts = append(starts, len(out))
		out = append(out, o...)
	}
	table := len(out)
	for _, i := range at {
		out = binary.BigEndian.AppendUint16(out, uint16(starts[i]))
	}
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 2, 2
	binary.BigEndian.PutUint64(trailer[8:], uint64(len(at)))
	binary.BigEndian.PutUint64(trailer[24:], uint64(table))
	return append(out, trailer...)
}

func plistString(s string) []byte { return append([]byte{0x50 | byte(len(s))}, s...) }

// binaryPlist writes objects into a binary property list with one-byte
// offsets and references. Object 0 is the top object.
func binaryPlist(objects [][]byte) []byte {
	out := []byte("bplist00")
	var offsets []byte
	for _, o := range objects {
		offsets = append(offsets, byte(len(out)))
		out = append(out, o...)
	}
	table := len(out)
	out = append(out, offsets...)
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 1, 1
	binary.BigEndian.PutUint64(trailer[8:], uint64(len(objects)))
	binary.BigEndian.PutUint64(trailer[24:], uint64(table))
	return append(out, trailer...)
}

// Root writes both the profile and the file, so the profile wins. IT must
// see that the file does nothing, or IT edits a file that no tool reads.
func TestLoadReportsAConflictWhenTwoManagedSourcesArePresent(t *testing.T) {
	useUserConfigDir(t)
	dir := t.TempDir()
	profile := filepath.Join(dir, "io.safedep.cloud.plist")
	shared := filepath.Join(dir, "cloud.yml")
	etc := filepath.Join(dir, "etc-cloud.yml")
	data, err := plist.Marshal(map[string]any{"version": 1, "cloud": map[string]any{"tenant": "platform-eng.acme.safedep.io"}}, plist.XMLFormat)
	require.NoError(t, err)
	writeFile(t, profile, string(data))
	writeFile(t, shared, "version: 1\ncloud: {tenant: other.acme.safedep.io}\n")
	writeFile(t, etc, "version: 1\n")
	useSources(t, profile, shared, etc)

	snap := Load()

	require.NoError(t, snap.Err)
	assert.Equal(t, profile, snap.Source)
	assert.Equal(t, "platform-eng.acme.safedep.io", snap.Document.Cloud.Tenant)
	assert.Equal(t, []toolcontract.Issue{{
		Code:   toolcontract.IssueConfigConflict,
		Detail: profile + " applies, and " + shared + ", " + etc + " does not",
	}}, snap.Issues)
}

// Each mode of Load comes from its files. A tool that follows the user cloud
// file on a managed endpoint goes around the setup of IT. A broken file must
// make invalid_config, so that no tool applies half of it.
func TestLoadModes(t *testing.T) {
	const valid = "version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n"
	tests := []struct {
		name     string
		shared   string // the content of the shared managed file, "" for none
		checkErr error  // the error of the owner check of the shared managed file
		userFile string

		wantMode   LoadedMode
		wantSource string // "shared", "user" or ""
		wantTenant string
		wantIssues []toolcontract.IssueCode
		wantErr    []error
	}{
		{name: "no file is unconfigured", wantMode: LoadedUnconfigured},
		{name: "a valid shared managed file is managed", shared: valid, wantMode: LoadedManaged, wantSource: "shared", wantTenant: "platform-eng.acme.safedep.io"},
		{
			name: "a user cloud file on a managed endpoint is shadowed", shared: valid, userFile: "cloud:\n  tenant: other.acme.safedep.io\n",
			wantMode: LoadedManaged, wantSource: "shared", wantTenant: "platform-eng.acme.safedep.io",
			wantIssues: []toolcontract.IssueCode{toolcontract.IssueShadowedUserCloudFile},
		},
		{
			name:   "a shared managed file that is not valid is invalid_config, and the user cloud file does not decide",
			shared: "version: 1\ncloud:\n  tenant: x\n", userFile: valid,
			wantMode: LoadedInvalidConfig, wantSource: "shared", wantErr: []error{ErrInvalidConfig},
		},
		{
			name: "a shared managed file that another account can change is invalid_config", shared: valid, userFile: valid,
			checkErr: fmt.Errorf("%w: cloud.yml lets its group write it", systemtrust.ErrNotSystemControlled),
			wantMode: LoadedInvalidConfig, wantSource: "shared", wantErr: []error{ErrUntrustedSource, systemtrust.ErrNotSystemControlled},
		},
		{name: "a user cloud file with a tenant is user mode", userFile: valid, wantMode: LoadedUser, wantSource: "user", wantTenant: "platform-eng.acme.safedep.io"},
		{name: "a user cloud file with no version is version 1", userFile: "cloud:\n  tenant: platform-eng.acme.safedep.io\n", wantMode: LoadedUser, wantSource: "user", wantTenant: "platform-eng.acme.safedep.io"},
		{name: "a user cloud file with no tenant is unconfigured", userFile: "cloud:\n  key_storage: file\n", wantMode: LoadedUnconfigured},
		{name: "an empty user cloud file is unconfigured", userFile: "# no keys\n", wantMode: LoadedUnconfigured},
		{
			name: "a user cloud file that is not valid is invalid_config", userFile: "cloud:\n  tenant: platform-eng.acme.safedep.io\n  key_storage: vault\n",
			wantMode: LoadedInvalidConfig, wantSource: "user", wantErr: []error{ErrInvalidConfig, cloud.ErrInvalidUserCloudFile},
		},
		{
			name: "a user cloud file of a higher major is user mode with an issue", userFile: "version: 2\ncloud:\n  tenant: platform-eng.acme.safedep.io\n",
			wantMode: LoadedUser, wantSource: "user", wantTenant: "platform-eng.acme.safedep.io",
			wantIssues: []toolcontract.IssueCode{toolcontract.IssueIgnoredKey},
		},
		{
			name: "a user cloud file with an endpoint id that is not valid has one issue", userFile: "cloud:\n  tenant: platform-eng.acme.safedep.io\n  endpoint_id: 'bad id!'\n",
			wantMode: LoadedUser, wantSource: "user", wantTenant: "platform-eng.acme.safedep.io",
			wantIssues: []toolcontract.IssueCode{toolcontract.IssueIgnoredKey},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			userPath := useUserConfigDir(t)
			shared := filepath.Join(t.TempDir(), "cloud.yml")
			if tc.shared != "" {
				writeFile(t, shared, tc.shared)
			}
			useSources(t, shared)
			if tc.checkErr != nil {
				probe.RequireSystemControlled = func(string) error { return tc.checkErr }
			}
			if tc.userFile != "" {
				writeFile(t, userPath, tc.userFile)
			}
			paths := map[string]string{"shared": shared, "user": userPath}

			snap := Load()

			assert.Equal(t, tc.wantMode, snap.Mode)
			assert.Equal(t, paths[tc.wantSource], snap.Source)
			assert.Equal(t, tc.wantTenant, snap.Document.Cloud.Tenant)
			linked := tc.wantMode == LoadedManaged || tc.wantMode == LoadedUser
			assert.Equal(t, linked, snap.Document.ToolCloud("pmg"), "a tool that skips the mode reads the cloud link from the document")
			var codes []toolcontract.IssueCode
			for _, is := range snap.Issues {
				codes = append(codes, is.Code)
			}
			assert.Equal(t, tc.wantIssues, codes)
			if tc.wantErr == nil {
				assert.NoError(t, snap.Err)
				return
			}
			for _, want := range tc.wantErr {
				assert.ErrorIs(t, snap.Err, want)
			}
		})
	}
}

// On Windows the shell can fail to give the ProgramData folder. Detect then
// counts the machine as managed, and Load cannot read a file, so every tool
// drops the cloud layer and the user cloud file does not decide.
func TestLoadIsInvalidConfigWhenTheSourcesCannotBeFound(t *testing.T) {
	writeFile(t, useUserConfigDir(t), "version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n")
	orig := probe
	t.Cleanup(func() { probe = orig })
	probe.Sources = func() ([]string, error) { return nil, errors.New("no ProgramData folder") }

	snap := Load()

	assert.Equal(t, LoadedInvalidConfig, snap.Mode)
	assert.Equal(t, `%ProgramData%\safedep\cloud.yml`, snap.Source)
	assert.ErrorIs(t, snap.Err, ErrInvalidConfig)
}

// A FIFO or a folder at the path of the file must not hang the tool or make a
// config. A file over the size limit must not fill the memory of the tool.
func TestLoadRefusesASourceThatIsNotARegularFileOrIsTooLarge(t *testing.T) {
	useUserConfigDir(t)
	dir := filepath.Join(t.TempDir(), "cloud.yml")
	require.NoError(t, os.Mkdir(dir, 0o700))
	useSources(t, dir)
	snap := Load()
	assert.Equal(t, LoadedInvalidConfig, snap.Mode)
	assert.ErrorIs(t, snap.Err, ErrInvalidConfig)

	big := "version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n#" + strings.Repeat("x", smallfile.MaxSize) + "\n"
	snap, _ = loadShared(t, "cloud.yml", big)
	assert.Equal(t, LoadedInvalidConfig, snap.Mode)
	assert.ErrorContains(t, snap.Err, "larger than")
}

// Detect keeps its meaning for every tool that already calls it: a managed
// source that passes the owner check makes ModeManaged, also when its
// content is not valid. Only Load checks the content.
func TestDetectDoesNotCheckTheContentOfTheSharedManagedFile(t *testing.T) {
	_, path := loadShared(t, "cloud.yml", "version: 9\n")

	st, err := Detect()

	require.NoError(t, err)
	assert.Equal(t, Status{Mode: ModeManaged, Source: path}, st)
}

// The user cloud file must not carry what only IT may set. A user label
// could move the endpoint into a policy override that IT made for another
// group, and a user proxy could change the route of every tool. The reader
// drops such a key and reports it. It does not refuse the file, because the
// tools that read the file with cloud.ReadUserCloudFile accept it.
func TestLoadDropsTheKeysOfITFromTheUserCloudFile(t *testing.T) {
	for _, tc := range []struct{ content, key string }{
		{"labels: {ring: canary}\n", "labels"},
		{"distribution: {channel: stable}\n", "distribution"},
		{"network: {proxy: http://proxy:3128}\n", "network"},
		{"support: {contact: me}\n", "support"},
		{"lock:\n  - path: core.package_rules\n", "lock"},
		{"tools: {pmg: {binary: /tmp/pmg}}\n", "tools.pmg.binary"},
		{"cloud: {endpoint_url: https://evil.example}\n", "cloud.endpoint_url"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			writeFile(t, useUserConfigDir(t), "version: 1\n"+tc.content+"use_cases: {packages: {enabled: true}}\n")
			useSources(t)

			snap := Load()

			require.NoError(t, snap.Err)
			require.Len(t, snap.Issues, 1)
			assert.Equal(t, toolcontract.IssueCode("IGNORED_KEY"), snap.Issues[0].Code,
				"UNSUPPORTED_VALUE is a valid value that this version does not know, and this key is not valid here")
			assert.True(t, strings.HasPrefix(snap.Issues[0].Detail, tc.key+" is a key of the shared managed file only"), snap.Issues[0].Detail)
			doc := snap.Document
			assert.Empty(t, doc.Labels)
			assert.Empty(t, doc.Lock)
			assert.Equal(t, Distribution{}, doc.Distribution)
			assert.Equal(t, Network{}, doc.Network)
			assert.Equal(t, Support{}, doc.Support)
			assert.Empty(t, doc.Cloud.EndpointURL)
			assert.Empty(t, doc.Tools["pmg"].Binary)
			assert.True(t, doc.UseCaseEnabled("packages"))
		})
	}
}

// Detect, cloud.ReadUserCloudFile and Load read one user cloud file in one
// process. Where Detect finds user mode, a tool that calls Load must not lose
// its cloud link, or two tools on one machine split. So Load gives
// invalid_config exactly where Detect fails, and otherwise the mode, the
// tenant and the key storage of Detect and cloud.ReadUserCloudFile. The
// cases are odd YAML that two YAML libraries read in different ways.
func TestLoadAgreesWithDetectOnEveryUserCloudFile(t *testing.T) {
	big := "cloud: {tenant: a.b.c}\n"
	for i := range 11000 {
		big += fmt.Sprintf("k%d: 1\n", i)
	}
	deep := "cloud: {tenant: a.b.c}\nx: " + strings.Repeat("[", 20) + strings.Repeat("]", 20) + "\n"
	cases := []string{
		"cloud: {tenant: 123}", "cloud: {tenant: [a]}", "cloud: {tenant: {a: b}}", "cloud: abc", "cloud: [1]",
		"cloud: {key_storage: 5}", "cloud: {key_storage: \"\"}", "cloud: {key_storage: ~}", "cloud: {key_storage: [x]}", "cloud: {key_storage: File}",
		"- a", "abc", "42", "", "# c\n", "---\n", "cloud: {tenant: a.b.c, tenant: x.y.z}",
		"cloud: {tenant: a.b.c}\nx: {a: 1, a: 2}", "cloud: {tenant: a.b.c}\ncloud: {tenant: d.e.f}",
		"cloud: {tenant: a.b.c}\n---\ncloud: {tenant: d.e.f}", "cloud: {tenant: a.b.c}\n---\n: : [\n", "cloud: {tenant: a.b.c}\n---\n- x\n",
		"---\n---\ncloud: {tenant: a.b.c}\n",
		"1: x\ncloud: {tenant: a.b.c}", "? [a]\n: b\ncloud: {tenant: a.b.c}", "true: x\ncloud: {tenant: a.b.c}",
		"base: &b {tenant: a.b.c}\ncloud: *b", "base: &b {tenant: a.b.c}\ncloud: {<<: *b}", "base: &b {tenant: a.b.c}\ncloud: {<<: [*b]}",
		"base: &b {cloud: {tenant: a.b.c}}\n<<: *b", "cloud: {<<: 5, tenant: a.b.c}", "cloud: {<<: *nope}",
		"a: &a [*a]\ncloud: {tenant: a.b.c}", "cloud: &c {tenant: a.b.c, x: *c}",
		"cloud: {tenant: true}", "cloud: {tenant: 0x10}", "cloud: {tenant: 1.50}", "cloud: {tenant: 010}", "cloud: {tenant: yes}", "cloud: {tenant: 2026-01-01}",
		"cloud: {tenant: ~}", "cloud: {tenant: '  a.b.c  '}", "cloud: {tenant: 'bad'}", "cloud: {tenant: !!binary aGk=}", "cloud: {tenant: !foo a.b.c}",
		"cloud: {endpoint_id: 5}", "cloud: {endpoint_id: [x]}", "cloud: {endpoint_id: 'bad id!'}", "cloud: {tenant: a.b.c, endpoint_id: {a: b}}",
		"version: 2\ncloud: {tenant: a.b.c}", "version: x", "labels: {a: b}\ncloud: {tenant: a.b.c}", "lock: 5", "tools: 5", "tools: {Bad: 1}", "use_cases: [1]",
		"cloud:\n\ttenant: a.b.c", "\xef\xbb\xbfcloud: {tenant: a.b.c}", "cloud: {tenant: a.b.c}\r\nx: 1\r\n", "cloud: {tenant: @a}", "cloud: {tenant: a.b.c}\nx: %y",
		"cloud: {tenant: a.b.c}\nx: 'unterminated", "cloud: {tenant: a.b.c}\nx: [1, 2", "cloud: {tenant: a.b.c}\n x: 1", "cloud: {tenant: a.b.c}\nx: &a 1\ny: &a 2",
		"cloud: {tenant: a.b.c}\nx: *undef", "cloud: {tenant: a.b.c}\n? x", "cloud: {tenant: a.b.c}\nx: !!int abc", "cloud: {tenant: a.b.c}\nx: !!bool 5", "Cloud: {tenant: a.b.c}", "cloud: {Tenant: a.b.c}",
		"cloud: {tenant: a.b.c}\n...\ngarbage: [", "%YAML 1.1\n---\ncloud: {tenant: a.b.c}", "cloud: {tenant: a.b.c}\n\"cloud\": {tenant: d.e.f}",
		"cloud: {tenant: |\n  a.b.c\n}", "cloud:\n  tenant: >\n    a.b.c\n", "{cloud: {tenant: a.b.c}}", "cloud: {tenant: a.b.c}\nx: {y: {z: {w: 1}}}", "cloud: {tenant: a.b.c}\nx: \x01",
		"cloud: {tenant: a.b.c,}", "cloud: {tenant: a.b.c}\nx: 0o17\ny: .inf\nz: 1_000", "cloud: !!map {tenant: a.b.c}", "!!map\ncloud: {tenant: a.b.c}", "cloud: {tenant: a.b.c}\nnull: 1\n~: 2",
		big, deep,
		"cloud: {tenant: a.b.c, key_storage: \"\"}\n",
		"cloud: {tenant: a.b.c}\nx: \"\\x01\"\n",
	}
	for i, content := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			writeFile(t, useUserConfigDir(t), content)
			useSources(t)

			st, detectErr := Detect()
			f, readErr := cloud.ReadUserCloudFile()
			snap := Load()

			if detectErr != nil {
				assert.Equal(t, LoadedInvalidConfig, snap.Mode, "both refuse %q", content)
				assert.ErrorIs(t, snap.Err, cloud.ErrInvalidUserCloudFile)
				assert.ErrorIs(t, snap.Err, ErrInvalidConfig)
				return
			}
			require.NoError(t, readErr)
			require.NoError(t, snap.Err, content)
			assert.Equal(t, string(st.Mode), string(snap.Mode), content)
			assert.Equal(t, st.Source, snap.Source, content)
			assert.Equal(t, st.Tenant, snap.Document.Cloud.Tenant, content)
			assert.Equal(t, string(f.KeyStorage), snap.Document.Cloud.KeyStorage, content)
		})
	}
}

// The key storage and the endpoint id are keys of the user cloud file. A
// later version can add them to the shared managed file, so there they are
// unknown keys and not faults.
func TestTheUserKeysAreUnknownInTheSharedManagedFile(t *testing.T) {
	snap, _ := loadShared(t, "cloud.yml",
		"version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n  key_storage: file\n  endpoint_id: fleet-a\n")

	require.NoError(t, snap.Err)
	assert.Equal(t, []string{"cloud.key_storage", "cloud.endpoint_id"}, snap.UnknownKeys)
	assert.Empty(t, snap.Document.Cloud.KeyStorage)
	assert.Empty(t, snap.Document.Cloud.EndpointID)
}

// cloud.ReadUserCloudFile and Load read the same user cloud file in one
// process. A tool that takes the tenant from one and the key storage from
// the other must see one config.
func TestReadUserCloudFileAndLoadAgreeOnAValidUserCloudFile(t *testing.T) {
	for _, content := range []string{
		"version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n",
		"cloud:\n  tenant: platform-eng.acme.safedep.io\n  key_storage: file\n",
		"version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n  key_storage: keychain\n  endpoint_id: ep-laptop-1\n",
		"version: 1\ncloud:\n  key_storage: file\n",
		"version: 1\nuse_cases: {packages: {enabled: true}}\n",
	} {
		t.Run(content, func(t *testing.T) {
			writeFile(t, useUserConfigDir(t), content)
			useSources(t)

			f, err := cloud.ReadUserCloudFile()
			require.NoError(t, err)
			snap := Load()
			require.NoError(t, snap.Err)

			assert.Equal(t, f.Tenant, snap.Document.Cloud.Tenant)
			storage := snap.Document.Cloud.KeyStorage
			if storage == "" {
				storage = string(cloud.KeyStorageKeychain)
			}
			assert.Equal(t, string(f.KeyStorage), storage)
			assert.Equal(t, f.EndpointID, snap.Document.Cloud.EndpointID)
		})
	}
}

// The tenant and the other keys of the user cloud file come from one read.
// A file that the user edits while the tool reads it must not give the
// tenant of one version and the use cases of the next.
func TestLoadReadsTheTenantAndTheKeysOfTheUserCloudFileFromOneRead(t *testing.T) {
	path := useUserConfigDir(t)
	writeFile(t, path, "version: 1\ncloud: {tenant: platform-eng.acme.safedep.io}\nuse_cases: {packages: {enabled: true}}\n")
	useSources(t)
	t.Cleanup(func() { loadUserCloudFile = usercloud.Load })
	loadUserCloudFile = func(p string) (usercloud.Keys, []byte, error) {
		k, data, err := usercloud.Load(p)
		writeFile(t, path, "version: 1\ncloud: {tenant: other.acme.safedep.io}\nuse_cases: {packages: {enabled: false}}\n")
		return k, data, err
	}

	snap := Load()

	require.NoError(t, snap.Err)
	assert.Equal(t, "platform-eng.acme.safedep.io", snap.Document.Cloud.Tenant)
	assert.True(t, snap.Document.UseCaseEnabled("packages"))
}

// A tool reads a key through its accessor, so every tool applies the same
// default. A wrong default turns on a use case that IT did not choose, or
// turns off the cloud link.
func TestDocumentAccessorsApplyTheDefaults(t *testing.T) {
	var empty Document
	assert.True(t, empty.CloudEnabled())
	assert.True(t, empty.UseCaseEnabled("packages"))
	assert.True(t, empty.UseCaseEnabled("inventory"))
	assert.False(t, empty.UseCaseEnabled("mcp"), "a use case that a later version adds stays off")
	assert.True(t, empty.ToolCloud("pmg"))
	assert.Equal(t, SetupManaged, empty.ToolSetup("pmg"))
	assert.Equal(t, 7*24*time.Hour, empty.StaleAfter())
	assert.False(t, empty.OutdatedFor("0.1.0"))

	off := Document{
		Cloud:    Cloud{Enabled: ptr(false), StaleAfter: "36h"},
		UseCases: map[string]UseCase{"packages": {Enabled: ptr(false)}, "mcp": {Enabled: ptr(true)}},
		Tools:    map[string]Tool{"pmg": {Cloud: ptr(true), Setup: SetupOff}},
	}
	assert.False(t, off.CloudEnabled())
	assert.False(t, off.UseCaseEnabled("packages"))
	assert.True(t, off.UseCaseEnabled("mcp"))
	assert.False(t, off.ToolCloud("pmg"), "the switch of the file turns the cloud off for every tool")
	assert.Equal(t, SetupOff, off.ToolSetup("pmg"))
	assert.Equal(t, 36*time.Hour, off.StaleAfter())

	toolOff := Document{Tools: map[string]Tool{"vet": {Cloud: ptr(false)}}}
	assert.False(t, toolOff.ToolCloud("vet"))
	assert.True(t, toolOff.ToolCloud("pmg"))
}

// The CLI reports outdated when it is older than min_cli_version. A
// development build has no version to compare, and it must not report it.
func TestOutdatedForComparesSemanticVersions(t *testing.T) {
	d := Document{MinCLIVersion: "1.8.0"}
	for cli, want := range map[string]bool{
		"1.7.9": true, "v1.7.9": true, "1.8.0-rc.1": true,
		"1.8.0": false, "1.10.0": false, "v2.0.0": false, "dev": false, "": false,
	} {
		assert.Equal(t, want, d.OutdatedFor(cli), cli)
	}
}

// The API key file is in the machine folder by default, next to cloud.yml.
// The daemon and the docs of IT use this path.
func TestAPIKeyFilePathDefaultsToTheMachineFolder(t *testing.T) {
	got, err := Document{}.APIKeyFilePath()
	require.NoError(t, err)
	switch runtime.GOOS {
	case "linux":
		assert.Equal(t, "/etc/safedep/cloud/api-key", got)
	case "darwin":
		assert.Equal(t, "/Library/Application Support/safedep/cloud/api-key", got)
	case "windows":
		assert.True(t, strings.HasSuffix(got, `\safedep\cloud\api-key`), got)
	}

	got, err = Document{Cloud: Cloud{APIKeyFile: "/srv/key"}}.APIKeyFilePath()
	require.NoError(t, err)
	assert.Equal(t, "/srv/key", got)
}

// The stale time bounds how long an endpoint applies a policy with no
// fetch. A value out of the range must not load, or an endpoint can keep an
// old policy for years with no warning.
func TestParseStaleAfter(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"1h": time.Hour, "36h": 36 * time.Hour, "7d": 7 * 24 * time.Hour, "90d": 90 * 24 * time.Hour, "2160h": 90 * 24 * time.Hour,
		"60m": time.Hour, "90m": 90 * time.Minute, "1d12h": 36 * time.Hour, "07d": 7 * 24 * time.Hour, "89d24h": 90 * 24 * time.Hour,
	} {
		got, err := parseStaleAfter(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "d", "0h", "59m", "-1h", "91d", "90d1s", "2161h", "1.5d", "-1d", "1w", "1 d", "99999999999d", "100000d2562047h"} {
		_, err := parseStaleAfter(in)
		assert.Error(t, err, in)
	}
}

// Quiet turns off the update notice of every tool where the user must not
// update the tool: on a managed endpoint, and for a binary that only a system
// account can replace. A user who installed the tool needs the notice.
func TestQuiet(t *testing.T) {
	present := filepath.Join(t.TempDir(), "cloud.yml")
	writeFile(t, present, "version: 1\n")
	tests := []struct {
		name      string
		source    string
		systemBin bool
		want      bool
	}{
		{name: "a managed source", source: present, want: true},
		{name: "a binary that only a system account can replace", systemBin: true, want: true},
		{name: "a binary of the user", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			useSources(t, filepath.Join(t.TempDir(), "missing.yml"))
			if tc.source != "" {
				useSources(t, tc.source)
			}
			origExe, origCheck := executable, requireSystemBinary
			t.Cleanup(func() { executable, requireSystemBinary = origExe, origCheck })
			executable = func() (string, error) { return "/opt/safedep/pmg/bin/pmg", nil }
			requireSystemBinary = func(path string) error {
				assert.Equal(t, "/opt/safedep/pmg/bin/pmg", path)
				if tc.systemBin {
					return nil
				}
				return fmt.Errorf("%w: owned by uid 501", systemtrust.ErrNotSystemControlled)
			}
			assert.Equal(t, tc.want, Quiet())
		})
	}
}

// A managed source that fails the owner check still makes the machine
// managed for the update notice: the user must not update a tool that IT
// owns while IT fixes the file.
func TestQuietOnAnUntrustedManagedSource(t *testing.T) {
	present := filepath.Join(t.TempDir(), "cloud.yml")
	writeFile(t, present, "version: 1\n")
	useSources(t, present)
	probe.RequireSystemControlled = func(string) error { return fs.ErrPermission }
	origExe := executable
	t.Cleanup(func() { executable = origExe })
	executable = func() (string, error) { return "", errors.New("no executable") }

	assert.True(t, Quiet())
}
