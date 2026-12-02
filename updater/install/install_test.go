package install

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const pmgScript = "https://raw.githubusercontent.com/safedep/pmg/main/install.sh"

var (
	pmgSpec = Spec{
		Binary:     "pmg",
		Homebrew:   Homebrew{Cask: "safedep/tap/pmg"},
		NPM:        NPM{Package: "@safedep/pmg"},
		Go:         Go{Package: "github.com/safedep/pmg", Env: "CGO_ENABLED=0"},
		Script:     Script{URL: pmgScript},
		Chocolatey: Chocolatey{Package: "pmg", Dir: "safedep/pmg"},
	}
	vetSpec = Spec{
		Binary:   "vet",
		Homebrew: Homebrew{Cask: "safedep/tap/vet", Formula: "vet"},
		NPM:      NPM{Package: "@safedep/vet"},
		Go:       Go{Package: "github.com/safedep/vet"},
	}
	gryphSpec = Spec{
		Binary:   "gryph",
		Homebrew: Homebrew{Formula: "safedep/tap/gryph"},
		NPM:      NPM{Package: "@safedep/gryph"},
		Go:       Go{Package: "github.com/safedep/gryph/cmd/gryph"},
		Script:   Script{URL: "https://raw.githubusercontent.com/safedep/gryph/main/install.sh"},
	}
)

func TestDetect(t *testing.T) {
	const (
		goCommand    = "CGO_ENABLED=0 go install github.com/safedep/pmg@latest"
		chocoRoot    = `C:\ProgramData\chocolatey`
		programFiles = `C:\Program Files`
	)
	pathList := func(dirs ...string) string { return strings.Join(dirs, string(filepath.ListSeparator)) }
	localBinPath := pathList("/usr/bin", "/home/dev/.local/bin")
	systemBinPath := pathList("/usr/bin", "/usr/local/bin")
	chocoPackage := filepath.Join(chocoRoot, "lib", "pmg")
	scriptCommand := "curl -fsSL " + pmgScript + " | sh"
	npmCommand := func(prefix string) string { return "npm install -g --prefix " + prefix + " @safedep/pmg@latest" }

	tests := []struct {
		name       string
		spec       Spec
		executable string
		windows    bool
		env        map[string]string
		exists     []string
		resolve    map[string]string
		want       Install
	}{
		{
			name:       "homebrew cask",
			executable: "/opt/homebrew/Caskroom/pmg/1.6.2/pmg",
			want:       Install{Method: MethodHomebrew, Command: "brew upgrade --cask safedep/tap/pmg"},
		},
		{
			name:       "homebrew formula from a tap",
			spec:       gryphSpec,
			executable: "/opt/homebrew/Cellar/gryph/0.9.0/bin/gryph",
			want:       Install{Method: MethodHomebrew, Command: "brew upgrade safedep/tap/gryph"},
		},
		{
			name:       "homebrew core formula",
			spec:       vetSpec,
			executable: "/home/linuxbrew/.linuxbrew/Cellar/vet/1.12.0/bin/vet",
			want:       Install{Method: MethodHomebrew, Command: "brew upgrade vet"},
		},
		{
			name:       "a formula path for a tool with only a cask has no method",
			executable: "/opt/homebrew/Cellar/pmg/1.6.2/bin/pmg",
			want:       Install{},
		},
		{
			name:       "npm global root",
			executable: "/usr/lib/node_modules/@safedep/pmg/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			exists:     []string{filepath.FromSlash("/usr/bin/pmg")},
			want:       Install{Method: MethodNPM, Command: npmCommand(`'/usr'`)},
		},
		{
			name:       "npm global root on windows",
			executable: `C:\Users\dev\AppData\Roaming\npm\node_modules\@safedep\pmg\node_modules\@safedep\pmg-win32-x64\bin\pmg.exe`,
			windows:    true,
			exists:     []string{filepath.FromSlash("C:/Users/dev/AppData/Roaming/npm/pmg.cmd")},
			want:       Install{Method: MethodNPM, Command: npmCommand(`"C:\Users\dev\AppData\Roaming\npm"`)},
		},
		{
			name:       "npm global root of another tool",
			spec:       vetSpec,
			executable: "/usr/local/lib/node_modules/@safedep/vet/bin/vet",
			exists:     []string{filepath.FromSlash("/usr/local/bin/vet")},
			want:       Install{Method: MethodNPM, Command: "npm install -g --prefix '/usr/local' @safedep/vet@latest"},
		},
		{
			name:       "npm under a node runtime that mise manages",
			executable: "/home/dev/.local/share/mise/installs/node/22.1.0/lib/node_modules/@safedep/pmg/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			exists:     []string{filepath.FromSlash("/home/dev/.local/share/mise/installs/node/22.1.0/bin/pmg")},
			want:       Install{Method: MethodNPM, Command: npmCommand(`'/home/dev/.local/share/mise/installs/node/22.1.0'`)},
		},
		{
			name:       "nvm-windows global with its shim",
			executable: `C:\Users\dev\AppData\Local\nvm\v22.1.0\node_modules\@safedep\pmg\node_modules\@safedep\pmg-win32-x64\bin\pmg.exe`,
			windows:    true,
			exists:     []string{filepath.FromSlash("C:/Users/dev/AppData/Local/nvm/v22.1.0/pmg.cmd")},
			want:       Install{Method: MethodNPM, Command: npmCommand(`"C:\Users\dev\AppData\Local\nvm\v22.1.0"`)},
		},
		{
			name:       "node installer prefix with a space on windows",
			executable: `C:\Program Files\nodejs\node_modules\@safedep\pmg\node_modules\@safedep\pmg-win32-x64\bin\pmg.exe`,
			windows:    true,
			exists:     []string{filepath.FromSlash("C:/Program Files/nodejs/pmg.cmd")},
			want:       Install{Method: MethodNPM, Command: npmCommand(`"C:\Program Files\nodejs"`)},
		},
		{
			name:       "npm global root on windows ignores case",
			executable: `C:\Users\dev\AppData\Roaming\npm\NODE_MODULES\@safedep\pmg\node_modules\@safedep\pmg-win32-x64\bin\pmg.exe`,
			windows:    true,
			exists:     []string{filepath.FromSlash("C:/Users/dev/AppData/Roaming/npm/pmg.cmd")},
			want:       Install{Method: MethodNPM, Command: npmCommand(`"C:\Users\dev\AppData\Roaming\npm"`)},
		},
		{
			name:       "a renamed binary in the global package has no command",
			executable: "/usr/lib/node_modules/@safedep/pmg/node_modules/@safedep/pmg-linux-x64/bin/pmg-dev",
			exists:     []string{filepath.FromSlash("/usr/bin/pmg")},
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "a prefix with shell characters has no command",
			executable: "/opt/$(touch x)/lib/node_modules/@safedep/pmg/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			exists:     []string{filepath.FromSlash("/opt/$(touch x)/bin/pmg")},
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "a prefix with a quote has no command",
			executable: "/opt/it's/lib/node_modules/@safedep/pmg/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			exists:     []string{filepath.FromSlash("/opt/it's/bin/pmg")},
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "a project under a lib directory has no command",
			executable: "/srv/app/lib/node_modules/@safedep/pmg/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "a windows project under an npm directory has no command",
			executable: `C:\work\npm\node_modules\@safedep\pmg\node_modules\@safedep\pmg-win32-x64\bin\pmg.exe`,
			windows:    true,
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "pnpm global has no command",
			executable: "/home/dev/.local/share/pnpm/global/5/.pnpm/@safedep+pmg-linux-x64@1.6.2/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "bun global has no command",
			executable: "/home/dev/.bun/install/global/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "npx cache has no command",
			executable: "/home/dev/.npm/_npx/abc123/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "project dependency has no command",
			executable: "/work/app/node_modules/@safedep/pmg-linux-x64/bin/pmg",
			want:       Install{Method: MethodNPM},
		},
		{
			name:       "mise has no command",
			executable: "/home/dev/.local/share/mise/installs/github-safedep-pmg/1.6.2/pmg",
			want:       Install{Method: MethodMise},
		},
		{
			name:       "mise npm backend has no command",
			executable: "/home/dev/.local/share/mise/installs/npm-safedep-pmg/1.6.2/lib/node_modules/@safedep/pmg/bin/pmg",
			want:       Install{Method: MethodMise},
		},
		{
			name:       "chocolatey",
			executable: `C:\Program Files\SafeDep\pmg\pmg.exe`,
			windows:    true,
			env:        map[string]string{"ChocolateyInstall": chocoRoot, "ProgramFiles": programFiles},
			exists:     []string{chocoPackage},
			want:       Install{Method: MethodChocolatey, Command: "choco upgrade pmg"},
		},
		{
			name:       "msi on a machine with chocolatey but no pmg package has no command",
			executable: `C:\Program Files\SafeDep\pmg\pmg.exe`,
			windows:    true,
			env:        map[string]string{"ChocolateyInstall": chocoRoot, "ProgramFiles": programFiles},
			want:       Install{},
		},
		{
			name:       "msi without chocolatey has no command",
			executable: `C:\Program Files\SafeDep\pmg\pmg.exe`,
			windows:    true,
			env:        map[string]string{"ProgramFiles": programFiles},
			want:       Install{},
		},
		{
			name:       "go install on a chocolatey machine",
			executable: `C:\Users\dev\go\bin\pmg.exe`,
			windows:    true,
			env:        map[string]string{"ChocolateyInstall": chocoRoot, "ProgramFiles": programFiles, "GOBIN": `C:\Users\dev\go\bin`},
			exists:     []string{chocoPackage},
			want:       Install{Method: MethodGo, Command: "go install github.com/safedep/pmg@latest"},
		},
		{
			name:       "go install in the default GOPATH",
			executable: "/home/dev/go/bin/pmg",
			want:       Install{Method: MethodGo, Command: goCommand},
		},
		{
			name:       "go install of a command package",
			spec:       gryphSpec,
			executable: "/home/dev/go/bin/gryph",
			want:       Install{Method: MethodGo, Command: "go install github.com/safedep/gryph/cmd/gryph@latest"},
		},
		{
			name:       "go install under a go runtime that mise manages",
			executable: "/home/dev/.local/share/mise/installs/go/1.26.0/bin/pmg",
			env:        map[string]string{"GOBIN": "/home/dev/.local/share/mise/installs/go/1.26.0/bin"},
			want:       Install{Method: MethodGo, Command: goCommand},
		},
		{
			name:       "go bin with another binary name has no command",
			executable: "/home/dev/go/bin/pmg-dev",
			want:       Install{},
		},
		{
			name:       "go bin with a symlinked home",
			executable: "/data/home/dev/go/bin/pmg",
			resolve:    map[string]string{"/home/dev/go/bin": "/data/home/dev/go/bin"},
			want:       Install{Method: MethodGo, Command: goCommand},
		},
		{
			name:       "GOBIN on windows ignores case",
			executable: `C:\Tools\GoBin\pmg.exe`,
			windows:    true,
			env:        map[string]string{"GOBIN": `c:\tools\gobin`},
			want:       Install{Method: MethodGo, Command: "go install github.com/safedep/pmg@latest"},
		},
		{
			name:       "GOBIN that is also the script directory is a guess",
			executable: "/home/dev/.local/bin/pmg",
			env:        map[string]string{"GOBIN": "/home/dev/.local/bin", "PATH": localBinPath},
			want:       Install{},
		},
		{
			name:       "a Go env that sets GOBIN has no command",
			spec:       Spec{Binary: "pmg", Go: Go{Package: "github.com/safedep/pmg", Env: "CGO_ENABLED=0 GOBIN=/opt/other"}},
			executable: "/home/dev/go/bin/pmg",
			want:       Install{Method: MethodGo},
		},
		{
			name:       "chocolatey through a junction of Program Files",
			executable: `D:\Apps\SafeDep\pmg\pmg.exe`,
			windows:    true,
			env:        map[string]string{"ChocolateyInstall": chocoRoot, "ProgramFiles": programFiles},
			exists:     []string{chocoPackage},
			resolve:    map[string]string{"C:/Program Files/safedep/pmg": "D:/Apps/SafeDep/pmg"},
			want:       Install{Method: MethodChocolatey, Command: "choco upgrade pmg"},
		},
		{
			name:       "go install in GOBIN",
			executable: "/opt/gobin/pmg",
			env:        map[string]string{"GOBIN": "/opt/gobin"},
			want:       Install{Method: MethodGo, Command: goCommand},
		},
		{
			name:       "GOPATH bin when GOBIN points elsewhere has no command",
			executable: "/home/dev/go/bin/pmg",
			env:        map[string]string{"GOBIN": "/opt/gobin"},
			want:       Install{},
		},
		{
			name:       "go install in the first GOPATH entry",
			executable: "/work/gopath/bin/pmg",
			env:        map[string]string{"GOPATH": pathList("/work/gopath", "/home/dev/go")},
			want:       Install{Method: MethodGo, Command: goCommand},
		},
		{
			name:       "a later GOPATH entry has no command",
			executable: "/home/dev/go/bin/pmg",
			env:        map[string]string{"GOPATH": pathList("/work/gopath", "/home/dev/go")},
			want:       Install{},
		},
		{
			name:       "install script in the user bin directory",
			executable: "/home/dev/.local/bin/pmg",
			env:        map[string]string{"PATH": localBinPath},
			want:       Install{Method: MethodScript, Command: scriptCommand},
		},
		{
			name:       "install script in /usr/local/bin",
			executable: "/usr/local/bin/pmg",
			env:        map[string]string{"PATH": systemBinPath},
			want:       Install{Method: MethodScript, Command: scriptCommand},
		},
		{
			name:       "/usr/local/bin when the script would pick the user bin directory",
			executable: "/usr/local/bin/pmg",
			env:        map[string]string{"PATH": pathList(localBinPath, "/usr/local/bin")},
			want:       Install{},
		},
		{
			name:       "user bin directory with a trailing slash in PATH has no command",
			executable: "/home/dev/.local/bin/pmg",
			env:        map[string]string{"PATH": pathList("/usr/bin", "/home/dev/.local/bin/")},
			want:       Install{},
		},
		{
			name:       "/usr/local/bin with a trailing slash user bin entry in PATH",
			executable: "/usr/local/bin/pmg",
			env:        map[string]string{"PATH": pathList("/usr/bin", "/home/dev/.local/bin/", "/usr/local/bin")},
			want:       Install{Method: MethodScript, Command: scriptCommand},
		},
		{
			name:       "script directory with another binary name has no command",
			executable: "/usr/local/bin/pmg-1.5",
			env:        map[string]string{"PATH": systemBinPath},
			want:       Install{},
		},
		{
			name:       "a spec with no binary name gives no go command",
			spec:       Spec{Go: Go{Package: "github.com/safedep/pmg"}},
			executable: "/home/dev/go/bin/pmg",
			want:       Install{},
		},
		{
			name:       "a tool with no install script has no command in /usr/local/bin",
			spec:       vetSpec,
			executable: "/usr/local/bin/vet",
			env:        map[string]string{"PATH": systemBinPath},
			want:       Install{},
		},
		{
			name:       "an unknown path has no command",
			executable: "/usr/bin/pmg",
			want:       Install{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := tt.spec
			if spec == (Spec{}) {
				spec = pmgSpec
			}
			got := detect(spec, host{
				executable: tt.executable,
				home:       "/home/dev",
				windows:    tt.windows,
				getenv:     func(key string) string { return tt.env[key] },
				exists:     func(path string) bool { return slices.Contains(tt.exists, path) },
				resolve: func(path string) string {
					if resolved, ok := tt.resolve[path]; ok {
						return resolved
					}
					return path
				},
			})
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestWithGoEnvFile(t *testing.T) {
	configDir := filepath.FromSlash("/home/dev/.config")
	defaultFile := filepath.Join(configDir, "go", "env")
	tests := []struct {
		name  string
		env   map[string]string
		files map[string]string
		key   string
		want  string
	}{
		{"saved GOBIN", nil, map[string]string{defaultFile: "GOBIN=/opt/gobin\nGOPROXY=direct\n"}, "GOBIN", "/opt/gobin"},
		{"process GOBIN wins", map[string]string{"GOBIN": "/env/bin"}, map[string]string{defaultFile: "GOBIN=/opt/gobin\n"}, "GOBIN", "/env/bin"},
		{"GOENV names the file", map[string]string{"GOENV": "/custom/env"}, map[string]string{"/custom/env": "GOPATH=/work/gopath\n"}, "GOPATH", "/work/gopath"},
		{"GOENV off ignores the file", map[string]string{"GOENV": "off"}, map[string]string{defaultFile: "GOBIN=/opt/gobin\n"}, "GOBIN", ""},
		{"other keys come only from the process", nil, map[string]string{defaultFile: "ChocolateyInstall=/x\n"}, "ChocolateyInstall", ""},
		{"no file", nil, nil, "GOBIN", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := withGoEnvFile(
				func(key string) string { return tt.env[key] },
				func(path string) ([]byte, error) {
					data, ok := tt.files[path]
					if !ok {
						return nil, fs.ErrNotExist
					}
					return []byte(data), nil
				},
				configDir,
			)
			assert.Equal(t, tt.want, getenv(tt.key))
		})
	}
}
