package toolcontract

import (
	"fmt"
	"regexp"
	"strconv"
)

// ContractName is the name of the contract, without the major.
const ContractName = "safedep.tool"

// CurrentMajor is the major of the contract that this version of dry
// describes.
const CurrentMajor = 1

// Contract is the value of Version.Contract.
type Contract struct {
	// Major is 0 for a legacy binary, whose version output names no
	// contract.
	Major int
}

// Legacy reports whether the binary has no contract. The CLI reports its
// version and does not set it up.
func (c Contract) Legacy() bool { return c.Major == 0 }

// Supported reports whether the CLI can run the binary: the current major or
// the one before it.
func (c Contract) Supported() bool {
	return c.Major >= 1 && c.Major >= CurrentMajor-1 && c.Major <= CurrentMajor
}

func (c Contract) String() string {
	if c.Legacy() {
		return "legacy"
	}
	return ContractName + "/" + strconv.Itoa(c.Major)
}

var contractValue = regexp.MustCompile(`^safedep\.tool/([1-9][0-9]{0,5})$`)

// ParseContract reads the contract of a version output, such as
// "safedep.tool/1". An empty value is a legacy binary, with no error. Any
// other value that is not the name and a major is an error.
func ParseContract(s string) (Contract, error) {
	if s == "" {
		return Contract{}, nil
	}
	m := contractValue.FindStringSubmatch(s)
	if m == nil {
		return Contract{}, fmt.Errorf("toolcontract: %q is not a contract such as %s/%d", s, ContractName, CurrentMajor)
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return Contract{}, fmt.Errorf("toolcontract: %q is not a contract: %w", s, err)
	}
	return Contract{Major: major}, nil
}
