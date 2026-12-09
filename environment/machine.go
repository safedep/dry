package environment

import (
	"os"
	"runtime"
	"strings"

	"github.com/safedep/dry/log"
)

// HostKindMachine is the machine that the process runs on. It is the last
// host of every Environment. It is the only host when Detect finds no more
// specific host, such as a laptop, a desktop or a server. It is also the only
// host on a CI runner or in a Pod that no detector knows yet, so it means "no
// more specific host", not "a workstation".
const HostKindMachine HostKind = "machine"

// hostname is a seam. Tests set a fixed name or an error.
var hostname = os.Hostname

// Machine is the machine that the process runs on.
type Machine struct {
	// Hostname is empty when the operating system does not give it.
	Hostname string
	// OS and Arch are runtime.GOOS and runtime.GOARCH.
	OS   string
	Arch string
}

// Kind returns HostKindMachine.
func (Machine) Kind() HostKind { return HostKindMachine }

// EndpointID returns empty. The endpoint id of a machine is its machine id,
// and cloud/endpointidentity reads it. This package does not import cloud.
func (Machine) EndpointID() string { return "" }

func detectMachine() Machine {
	m := Machine{OS: runtime.GOOS, Arch: runtime.GOARCH}
	name, err := hostname()
	if err != nil {
		log.Debugf("environment: read the host name: %v", err)
		return m
	}
	m.Hostname = strings.TrimSpace(name)
	return m
}
