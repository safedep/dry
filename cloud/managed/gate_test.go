package managed

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

// vet turns its inventory sync off from the shared managed file and from the
// user cloud file, also from a user cloud file that names no tenant. A key
// that one file honours and the other ignores would send events that the
// person or IT turned off.
func TestGateGivesTheSameAnswerInEveryFile(t *testing.T) {
	const tenant = "  tenant: platform-eng.acme.safedep.io\n"
	files := []struct {
		name   string
		shared bool
		tenant bool
		on     GateState
	}{
		{name: "shared managed file", shared: true, tenant: true, on: GateOn},
		{name: "user cloud file", tenant: true, on: GateOn},
		{name: "user cloud file with no tenant", on: GateNoConfig},
	}
	keys := []struct {
		name          string
		content       string
		useCase       string
		wantOff       string
		wantByDefault bool
	}{
		{name: "no key", useCase: "inventory"},
		{name: "cloud on", content: "  enabled: true\n", useCase: "inventory"},
		{name: "cloud off", content: "  enabled: false\n", useCase: "inventory", wantOff: "cloud.enabled"},
		{name: "tool off", content: "tools:\n  vet:\n    cloud: false\n", useCase: "inventory", wantOff: "tools.vet.cloud"},
		{name: "other tool off", content: "tools:\n  pmg:\n    cloud: false\n", useCase: "inventory"},
		{name: "use case off", content: "use_cases:\n  inventory:\n    enabled: false\n", useCase: "inventory", wantOff: "use_cases.inventory.enabled"},
		{name: "use case off, tool only", content: "use_cases:\n  inventory:\n    enabled: false\n"},
		{name: "use case off by default", useCase: "agents", wantByDefault: true},
		{name: "use case off by default, named off", content: "use_cases:\n  agents:\n    enabled: false\n", useCase: "agents", wantOff: "use_cases.agents.enabled"},
		{name: "use case off by default, named on", content: "use_cases:\n  agents:\n    enabled: true\n", useCase: "agents"},
	}

	for _, f := range files {
		for _, k := range keys {
			t.Run(f.name+": "+k.name, func(t *testing.T) {
				userPath := useUserConfigDir(t)
				sharedPath := filepath.Join(t.TempDir(), "cloud.yml")
				useSources(t, sharedPath)

				content := "version: 1\ncloud:\n"
				if f.tenant {
					content += tenant
				}
				content += k.content
				path := userPath
				if f.shared {
					path = sharedPath
				}
				writeFile(t, path, content)

				want := Gate{State: f.on}
				if f.on == GateOn {
					want.Source = path
				}
				if k.wantOff != "" {
					want = Gate{State: GateOff, Source: path, Key: k.wantOff}
				}
				if k.wantByDefault && f.on == GateOn {
					want = Gate{State: GateOff, Source: path, ByDefault: true}
				}
				assert.Equal(t, want, Load().Gate("vet", k.useCase))
			})
		}
	}
}

// A key that does not touch the gate must not change its answer. A user cloud
// file with only cloud.key_storage gives the answer of no file.
func TestGateOfAUserCloudFileWithOnlyTheKeyStorage(t *testing.T) {
	for _, useCase := range []string{"", "inventory", "scan"} {
		t.Run("use case "+useCase, func(t *testing.T) {
			userPath := useUserConfigDir(t)
			useSources(t, filepath.Join(t.TempDir(), "cloud.yml"))
			noFile := Load().Gate("vet", useCase)

			writeFile(t, userPath, "cloud:\n  key_storage: file\n")
			assert.Equal(t, noFile, Load().Gate("vet", useCase))
			assert.Equal(t, Gate{State: GateNoConfig}, noFile)
		})
	}
}

func TestGateWithNoFileOrAConfigThatIsNotValid(t *testing.T) {
	tests := []struct {
		name   string
		shared string
		want   func(shared string) Gate
	}{
		{
			name: "no file",
			want: func(string) Gate { return Gate{State: GateNoConfig} },
		},
		{
			name:   "a shared managed file that is not valid",
			shared: "version: 1\ncloud:\n  tenant: x\n",
			want:   func(shared string) Gate { return Gate{State: GateOff, Source: shared} },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useUserConfigDir(t)
			shared := filepath.Join(t.TempDir(), "cloud.yml")
			useSources(t, shared)
			if tt.shared != "" {
				writeFile(t, shared, tt.shared)
			}
			assert.Equal(t, tt.want(shared), Load().Gate("vet", "inventory"))
		})
	}
}
