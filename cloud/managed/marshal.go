package managed

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"github.com/safedep/dry/cloud/internal/smallfile"
)

//go:embed cloud.schema.json
var schemaFile []byte

// schemaURL is the $id of the schema.
const schemaURL = "https://pkg.safedep.io/schema/cloud-1.schema.json"

var compileSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaFile))
	if err != nil {
		return nil, fmt.Errorf("parse the schema of cloud.yml: %w", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, fmt.Errorf("add the schema of cloud.yml: %w", err)
	}
	return c.Compile(schemaURL)
})

// SchemaJSON returns the JSON Schema of version 1 of the shared managed file,
// as the platform publishes it. An editor, the docs and the custom settings
// manifest of an MDM use it. The schema refuses a key that it does not name,
// and a value of an enumerated key that it does not list. A tool reads both
// with a warning, so a newer file works with an older tool.
func SchemaJSON() []byte {
	return bytes.Clone(schemaFile)
}

// Marshal writes d as the YAML of a shared managed file, with version: 1 on
// the first line. It sets the version to 1 when d has none.
//
// It is strict: d must pass the JSON Schema and every check of Load, and an
// unknown value of an enumerated key is an error. So a file that Marshal
// writes loads with no issue. The keys of the user cloud file only, such as
// cloud.key_storage, are an error. Marshal writes the YAML form only.
func Marshal(d Document) ([]byte, error) {
	if d.Version == 0 {
		d.Version = 1
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(d); err != nil {
		return nil, fmt.Errorf("cloud/managed: encode cloud.yml: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("cloud/managed: encode cloud.yml: %w", err)
	}
	out := buf.Bytes()
	if len(out) > smallfile.MaxSize {
		return nil, fmt.Errorf("%w: cloud.yml is larger than %d bytes, which Load does not read", ErrInvalidConfig, smallfile.MaxSize)
	}
	if _, err := parse("cloud.yml", out, scopeManaged, true); err != nil {
		return nil, err
	}
	if err := validateSchema(out); err != nil {
		return nil, err
	}
	return out, nil
}

// validateSchema checks YAML bytes against the JSON Schema.
func validateSchema(data []byte) error {
	s, err := compileSchema()
	if err != nil {
		return err
	}
	var generic any
	if err := yaml.Unmarshal(data, &generic); err != nil {
		return fmt.Errorf("cloud/managed: parse cloud.yml: %w", err)
	}
	asJSON, err := json.Marshal(generic)
	if err != nil {
		return fmt.Errorf("cloud/managed: convert cloud.yml to JSON: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		return fmt.Errorf("cloud/managed: convert cloud.yml to JSON: %w", err)
	}
	if err := s.Validate(doc); err != nil {
		// The text of the validator can quote a value, so the error names
		// only the keys.
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return fmt.Errorf("%w: cloud.yml does not match its schema at %s", ErrInvalidConfig, strings.Join(schemaFaults(ve), ", "))
		}
		return fmt.Errorf("%w: cloud.yml does not match its schema", ErrInvalidConfig)
	}
	return nil
}

// schemaFaults returns the dotted path of each value that fails, with "?"
// for a key that is not a plain name, as join writes it.
func schemaFaults(ve *jsonschema.ValidationError) []string {
	if len(ve.Causes) == 0 {
		path := ""
		for _, k := range ve.InstanceLocation {
			path = join(path, k)
		}
		if path == "" {
			path = "the top level"
		}
		return []string{path}
	}
	var out []string
	for _, c := range ve.Causes {
		for _, p := range schemaFaults(c) {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}
