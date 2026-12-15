// Package toolcontract holds the contract between the SafeDep CLI and each
// SafeDep tool, safedep.tool/1: the Go types and the JSON Schemas of the
// output of the fixed commands, the exit codes, the version of the contract
// and the issue codes that several tools share.
//
// Each tool has the same fixed commands:
//
//	<tool> version -o json                  Version
//	<tool> setup install [--system] -o json Report with Result and Changed
//	<tool> setup remove [--system] -o json  Report with Result and Changed
//	<tool> status -o json                   Report with State
//	<tool> config show --origin -o json     ConfigShow
//
// A command prints one JSON document on stdout and its messages on stderr.
// Within a major of the contract, a tool only adds fields and values. So a
// reader takes a field or a value that it does not know: the schemas allow
// more properties in every object, and check only the form of a value such
// as a state. The package toolcontract/conformance checks a tool binary
// against the contract.
package toolcontract
