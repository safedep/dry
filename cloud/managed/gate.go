package managed

// GateState is the answer of Snapshot.Gate.
type GateState string

const (
	// GateOn is a file that links the machine to SafeDep Cloud, with no key
	// that turns the tool or the use case off.
	GateOn GateState = "on"

	// GateOff is a file that turns the tool or the use case off, or a config
	// that is not valid.
	GateOff GateState = "off"

	// GateNoConfig is a machine with no file that links it to SafeDep Cloud
	// and no key that turns the tool or the use case off. The tool applies
	// its own config.
	GateNoConfig GateState = "no_config"
)

// Gate is the state of one tool and one use case, with the file and the key
// that decided.
type Gate struct {
	State GateState
	// Source is the path of the file that decided. It is empty for
	// GateNoConfig.
	Source string
	// Key is the dotted key that turned the tool or the use case off, such as
	// tools.vet.cloud. It is empty when no single key decided: for GateOn,
	// for GateNoConfig and for a config that is not valid.
	Key string
}

// Gate returns whether the tool and the use case link to SafeDep Cloud. An
// empty useCase checks the tool only.
//
// The shared managed file and the user cloud file give the same answer for
// the same keys. cloud.enabled: false, tools.<tool>.cloud: false and
// use_cases.<useCase>.enabled: false each give GateOff with the key. A use
// case that UseCaseEnabled turns off by default also gives GateOff.
//
// A user cloud file that names no tenant does not link the machine. Its keys
// can still turn the tool off, so Gate reads cloud.enabled as the file holds
// it, before Load turns the cloud link off. With no key that turns the tool
// off, such a file gives GateNoConfig, as no file does.
//
// In invalid_config mode Gate returns GateOff with Snapshot.Source, because
// every tool drops the cloud layer. The tool shows Snapshot.Err.
func (s Snapshot) Gate(tool, useCase string) Gate {
	if s.Mode == LoadedInvalidConfig {
		return Gate{State: GateOff, Source: s.Source}
	}

	doc, source := s.Document, s.Source
	if s.Mode == LoadedUnconfigured {
		if s.file == "" {
			return Gate{State: GateNoConfig}
		}
		doc.Cloud.Enabled, source = s.fileEnabled, s.file
	}

	off := func(key string) Gate { return Gate{State: GateOff, Source: source, Key: key} }
	switch {
	case !doc.CloudEnabled():
		return off("cloud.enabled")
	case !doc.ToolCloud(tool):
		return off("tools." + tool + ".cloud")
	case useCase != "" && !doc.UseCaseEnabled(useCase):
		return off("use_cases." + useCase + ".enabled")
	case s.Mode == LoadedUnconfigured:
		return Gate{State: GateNoConfig}
	}
	return Gate{State: GateOn, Source: source}
}
