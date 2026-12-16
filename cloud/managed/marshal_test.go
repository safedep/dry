package managed

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"howett.net/plist"

	"github.com/safedep/dry/cloud/internal/smallfile"
)

// The deploy kit writes cloud.yml with Marshal, and every tool reads it with
// Load. A key that the write and the read see differently changes the config
// of a fleet.
func TestMarshalThenLoadGivesTheSameDocument(t *testing.T) {
	out, err := Marshal(fullDocument)
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(out, []byte("version: 1\n")), "version is the first line")

	snap, _ := loadShared(t, "cloud.yml", string(out))
	require.NoError(t, snap.Err)
	assert.Equal(t, fullDocument, snap.Document)
	assert.Empty(t, snap.Issues)
	assert.Empty(t, snap.UnknownKeys)

	minimal := Document{Cloud: Cloud{Tenant: "platform-eng.acme.safedep.io"}}
	out, err = Marshal(minimal)
	require.NoError(t, err)
	assert.Equal(t, "version: 1\ncloud:\n  tenant: platform-eng.acme.safedep.io\n", string(out))
}

// The deploy kit must not write a file that a tool reads with a warning or
// refuses. A typo in a value or a key of the user cloud file fails the write.
func TestMarshalRefusesADocumentThatIsNotStrictlyValid(t *testing.T) {
	tenant := Cloud{Tenant: "platform-eng.acme.safedep.io"}
	tests := []struct {
		name string
		doc  Document
		want string
	}{
		{name: "no tenant", doc: Document{}, want: "cloud.tenant is missing"},
		{name: "a higher major", doc: Document{Version: 2, Cloud: tenant}, want: "version is not 1"},
		{name: "an unknown setup", doc: Document{Cloud: tenant, Tools: map[string]Tool{"pmg": {Setup: "image"}}}, want: "tools.pmg.setup has a value that this version does not know"},
		{name: "an unknown channel", doc: Document{Cloud: tenant, Distribution: Distribution{Channel: "edge"}}, want: "distribution.channel"},
		{name: "an unknown response", doc: Document{Cloud: tenant, Integrity: Integrity{Response: "alert"}}, want: "integrity.response"},
		{name: "the key storage of the user cloud file", doc: Document{Cloud: Cloud{Tenant: tenant.Tenant, KeyStorage: "file"}}, want: "cloud.key_storage is a key of the user cloud file only"},
		{name: "the endpoint id of the user cloud file", doc: Document{Cloud: Cloud{Tenant: tenant.Tenant, EndpointID: "fleet"}}, want: "cloud.endpoint_id is a key of the user cloud file only"},
		{name: "a stale time out of range", doc: Document{Cloud: Cloud{Tenant: tenant.Tenant, StaleAfter: "100d"}}, want: "cloud.stale_after"},
		{name: "a lock with an effect on another path", doc: Document{Cloud: tenant, Lock: []Lock{{Path: "a.b", Effect: LockEffectTrust}}}, want: "only on core.package_rules"},
		{name: "an unknown lock effect", doc: Document{Cloud: tenant, Lock: []Lock{{Path: "core.package_rules", Effect: "BLOCK"}}}, want: "lock[0].effect must be TRUST"},
		{name: "a file larger than Load reads", doc: Document{Cloud: tenant, Network: Network{CAFile: "/" + strings.Repeat("a", smallfile.MaxSize)}}, want: "larger than"},
		{name: "a proxy with a path, which only the schema refuses", doc: Document{Cloud: tenant, Network: Network{Proxy: "http://proxy:3128/Zq9Secret"}}, want: "does not match its schema at network.proxy"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Marshal(tc.doc)
			require.ErrorIs(t, err, ErrInvalidConfig)
			assert.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "Zq9Secret", "the error never quotes a value")
		})
	}
}

// The schema refuses what the strict reader refuses, for the faults that a
// person makes most: an unknown key, an unknown value and a missing tenant.
func TestTheSchemaRefusesTheFaultsOfAPerson(t *testing.T) {
	for _, doc := range []string{
		"version: 1\ncloud: {tenant: a.b.safedep.io, tenent: x}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io}\ntools: {pmg: {enabled: false}}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io}\ntools: {pmg: {setup: auto}}\n",
		"version: 1\ncloud: {enabled: true}\n",
		"version: 2\ncloud: {tenant: a.b.safedep.io}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io}\nlock: [{path: a.b, effect: TRUST}]\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io}\nlock: [{path: core.package_rules, allow_loosen: true}]\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io}\nlock: [{path: core.package_rules, effect: BLOCK}]\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io}\nuse_cases: {Packages: {enabled: true}}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 7 days}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 1.5d}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: -1h}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 1d0}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: \" 7d\"}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: \"7d\u00a0\"}\n",
		"version: 1\nmin_cli_version: 1.8.0-01\ncloud: {tenant: a.b.safedep.io}\n",
		"version: 1\nmin_cli_version: 1.8.0-rc.01\ncloud: {tenant: a.b.safedep.io}\n",
	} {
		assert.Error(t, validateSchema([]byte(doc)), doc)
		_, err := parse("cloud.yml", []byte(doc), scopeManaged, true)
		assert.Error(t, err, doc)
	}
	for _, doc := range []string{
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 1h}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 2160h}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 1d}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 90d}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 1d12h}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 90m}\n",
		"version: 1\nmin_cli_version: 1.8.0-0\ncloud: {tenant: a.b.safedep.io}\n",
		"version: 1\nmin_cli_version: 1.8.0-rc.10.0a\ncloud: {tenant: a.b.safedep.io}\n",
	} {
		assert.NoError(t, validateSchema([]byte(doc)), doc)
		_, err := parse("cloud.yml", []byte(doc), scopeManaged, true)
		assert.NoError(t, err, doc)
	}
	assert.NoError(t, validateSchema([]byte("version: 1\ncloud: {enabled: false}\n")), "a file with the cloud link off needs no tenant")

	// A pattern cannot compare a duration with a range, so only the reader
	// refuses a stale time out of the range.
	for _, doc := range []string{
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 91d}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 2161h}\n",
		"version: 1\ncloud: {tenant: a.b.safedep.io, stale_after: 59m}\n",
	} {
		assert.NoError(t, validateSchema([]byte(doc)), doc)
		_, err := parse("cloud.yml", []byte(doc), scopeManaged, true)
		assert.ErrorContains(t, err, "from 1h to 90d", doc)
	}
}

// Each key of Document must be in the schema, and each key of the schema in
// Document. Otherwise Marshal refuses a field that the type offers, or the
// schema names a key that no tool reads.
func TestDocumentFieldsAgreeWithTheSchema(t *testing.T) {
	var schema map[string]any
	require.NoError(t, json.Unmarshal(SchemaJSON(), &schema))
	props := func(obj any) []string {
		var keys []string
		for k := range obj.(map[string]any)["properties"].(map[string]any) {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return keys
	}
	at := func(path ...string) any {
		var cur any = schema
		for _, p := range path {
			cur = cur.(map[string]any)[p]
		}
		return cur
	}
	tags := func(v any, skip ...string) []string {
		var keys []string
		rt := reflect.TypeOf(v)
		for i := range rt.NumField() {
			name := strings.Split(rt.Field(i).Tag.Get("yaml"), ",")[0]
			if !slices.Contains(skip, name) {
				keys = append(keys, name)
			}
		}
		slices.Sort(keys)
		return keys
	}

	assert.Equal(t, tags(Document{}), props(schema))
	assert.Equal(t, tags(Cloud{}, "key_storage", "endpoint_id"), props(at("properties", "cloud")), "the user keys are not in the schema of the shared managed file")
	assert.Equal(t, tags(Distribution{}), props(at("properties", "distribution")))
	assert.Equal(t, tags(Network{}), props(at("properties", "network")))
	assert.Equal(t, tags(Support{}), props(at("properties", "support")))
	assert.Equal(t, tags(Integrity{}), props(at("properties", "integrity")))
	assert.Equal(t, tags(UseCase{}), props(at("$defs", "useCase")))
	assert.Equal(t, tags(Tool{}), props(at("$defs", "tool")))
	assert.Equal(t, tags(Lock{}), props(at("properties", "lock", "items")))
}

// fuzzSeeds are files that reach each branch of the reader.
var fuzzSeeds = []string{
	fullFile,
	"",
	"version: 1\n",
	"version: 1\ncloud:\n  tenant: " + secret + "\n",
	"version: 1\ncloud: {tenant: a.b.c}\nlabels: {\"" + secret + "\": x}\n",
	"version: 1\ncloud: {tenant: a.b.c}\nlabels: {ok: \"" + secret + "\"}\n",
	"version: 1\ncloud: {tenant: a.b.c}\nlock: [{path: \"" + secret + "\"}]\n",
	"version: 1\ncloud: {tenant: a.b.c}\n\"" + secret + "\": 1\n",
	"version: 1\ncloud: {tenant: a.b.c, stale_after: \"" + secret + "\"}\n",
	"a: &x [1]\nb: *x\n",
	"version: 1\n---\nversion: 1\n",
	"- \"" + secret + "\"\n",
	"version: 1\ncloud: [\"" + secret + "\"\n",
	"version: !!binary aGVsbG8=\n",
	"<<: {version: 1}\n",
}

// The reader reads a file that a person or a script wrote. No input may
// panic the tool, and an error must never quote a value: a person can paste
// an API key into the file, and status output and logs show the error.
func FuzzParseYAML(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, sc := range []scope{scopeManaged, scopeUser} {
			_, err := parse("/etc/safedep/cloud.yml", data, sc, false)
			if err != nil && bytes.Contains(data, []byte(secret)) {
				assert.NotContains(t, err.Error(), secret)
			}
		}
	})
}

// The macOS profile is a property list that an MDM wrote. The same rules
// hold for it.
func FuzzParsePlist(f *testing.F) {
	for _, s := range fuzzSeeds {
		var v any
		if decodeYAMLAny(s, &v) != nil {
			continue
		}
		for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
			if data, err := plist.Marshal(v, format); err == nil {
				f.Add(data)
			}
		}
	}
	f.Add([]byte(`{ version = 1; }`))
	f.Add([]byte("bplist00"))
	f.Add(plistBomb())
	f.Add(binaryPlist([][]byte{{0xD2, 1, 1, 2, 2}, plistString("version"), {0x10, 0x01}}))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, err := parse("/Library/Managed Preferences/io.safedep.cloud.plist", data, scopeManaged, false)
		if err != nil && bytes.Contains(data, []byte(secret)) {
			assert.NotContains(t, err.Error(), secret)
		}
	})
}

// decodeYAMLAny reads a seed into the generic form that plist.Marshal takes.
func decodeYAMLAny(s string, v *any) error {
	tree, err := decodeYAML([]byte(s), false)
	if err != nil || tree == nil {
		return assert.AnError
	}
	*v = toAny(tree)
	return nil
}

func toAny(n *node) any {
	switch n.kind {
	case kindMap:
		m := map[string]any{}
		for i, k := range n.keys {
			if v := toAny(n.vals[i]); v != nil {
				m[k] = v
			}
		}
		return m
	case kindList:
		var l []any
		for _, it := range n.items {
			if v := toAny(it); v != nil {
				l = append(l, v)
			}
		}
		return l
	case kindScalar:
		if _, ok := n.value.(otherScalar); ok {
			return nil
		}
		return n.value
	}
	return nil
}
