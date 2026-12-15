package toolcontract

// Result is the result of a setup command, in Report.Result. It is an open
// set: a reader takes a result that it does not know.
type Result string

// The results of a setup command.
const (
	ResultOK           Result = "ok"
	ResultFailed       Result = "failed"
	ResultInvalidInput Result = "invalid_input"
	ResultPartial      Result = "partial"
	// ResultNotSupported: the tool has no such action on this OS or in
	// this scope. It changed nothing.
	ResultNotSupported Result = "not_supported"
)

// The exit codes of the fixed commands. They are the exit codes of the SafeDep
// CLI: 0 success, 1 failure, 3 invalid input or a refusal with nothing
// changed, 10 partial success.
const (
	ExitOK           = 0
	ExitFailed       = 1
	ExitInvalidInput = 3
	ExitPartial      = 10
)

// ExitCode returns the exit code of a setup command with the result r.
// not_supported changed nothing, so it exits as a refusal, with 3. The CLI
// reads Report.Result to tell it from invalid_input. An unknown result exits
// with 1.
func (r Result) ExitCode() int {
	switch r {
	case ResultOK:
		return ExitOK
	case ResultInvalidInput, ResultNotSupported:
		return ExitInvalidInput
	case ResultPartial:
		return ExitPartial
	}
	return ExitFailed
}
