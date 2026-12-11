// Package conformance checks a tool binary against the tool contract
// safedep.tool/1. Each SafeDep tool runs it from its acceptance suite,
// against the real binary:
//
//	func TestToolContract(t *testing.T) {
//		conformance.Run(t, conformance.Tool{Binary: pmgBinary, Name: "pmg"})
//	}
//
// Run runs one subtest for each case. The case names are stable, so a tool
// keeps one row of its catalog for each name of CaseNames.
//
// The cases run the setup commands of the tool for real, in a temporary
// home folder. The system case runs only as root, and it changes the
// machine as the managed install does. Run the harness in a disposable
// machine or container, as the acceptance suites do.
package conformance
