// Package schema holds the documents of the SafeDep release pipeline: products.yaml, release.lock and
// the tool manifest. Each loader checks the document against its JSON Schema before it decodes it, so
// a field that the schema does not name fails the load.
package schema

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"
)

// Platforms names each OS and architecture that the suite ships. darwin/all is the one universal macOS
// archive.
var Platforms = []string{"darwin/all", "linux/amd64", "linux/arm64", "windows/amd64"}

// Kind names one document type and its JSON Schema file.
type Kind string

const (
	KindProducts Kind = "products.schema.json"
	KindLock     Kind = "release-lock.schema.json"
	KindManifest Kind = "manifest.schema.json"
	// KindReleaseRecord is the schema of a release record. It refers to the artifact of the manifest
	// schema, so the two documents describe an artifact with one definition.
	KindReleaseRecord Kind = "release-record.schema.json"
)

// schemaBaseURL is the base of the $id of each schema. A schema refers to another by a relative URL, so
// the compiler must know each schema by its $id.
const schemaBaseURL = "https://pkg.safedep.io/schema/"

//go:embed *.schema.json
var schemaFiles embed.FS

var (
	compileOnce sync.Once
	compiled    map[Kind]*jsonschema.Schema
	compileErr  error
)

func schemas() (map[Kind]*jsonschema.Schema, error) {
	compileOnce.Do(func() {
		c := jsonschema.NewCompiler()
		kinds := []Kind{KindProducts, KindLock, KindManifest, KindReleaseRecord}
		for _, k := range kinds {
			raw, err := schemaFiles.ReadFile(string(k))
			if err != nil {
				compileErr = fmt.Errorf("read %s: %w", k, err)
				return
			}
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
			if err != nil {
				compileErr = fmt.Errorf("parse %s: %w", k, err)
				return
			}
			if err := c.AddResource(schemaBaseURL+string(k), doc); err != nil {
				compileErr = fmt.Errorf("add %s: %w", k, err)
				return
			}
		}
		compiled = map[Kind]*jsonschema.Schema{}
		for _, k := range kinds {
			s, err := c.Compile(schemaBaseURL + string(k))
			if err != nil {
				compileErr = fmt.Errorf("compile %s: %w", k, err)
				return
			}
			compiled[k] = s
		}
	})
	return compiled, compileErr
}

// SchemaJSON returns the JSON Schema of one document kind.
func SchemaJSON(k Kind) ([]byte, error) {
	return schemaFiles.ReadFile(string(k))
}

// validateJSON checks JSON bytes against the schema of kind.
func validateJSON(k Kind, data []byte) error {
	all, err := schemas()
	if err != nil {
		return err
	}
	if err := rejectDuplicateKeys(data); err != nil {
		return fmt.Errorf("parse JSON: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("parse JSON: %w", err)
	}
	if err := all[k].Validate(doc); err != nil {
		return fmt.Errorf("%s: %w", k, err)
	}
	return nil
}

// rejectDuplicateKeys fails when an object of data names one key twice. The schema check keeps the
// last member, but encoding/json merges two objects into one map. Without this check a document could
// pass the schema and still decode to a value that the schema did not check. yaml.v3 already refuses
// a duplicate key.
func rejectDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return walkJSONValue(dec, nil)
}

// walkJSONValue keeps the path as a stack of components and joins it only for the error. A copy of
// the full path on each call grows with the square of the depth, and a hostile document can nest
// thousands of levels before the schema check refuses it.
func walkJSONValue(dec *json.Decoder, path []string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ := keyTok.(string)
			if seen[key] {
				return fmt.Errorf("/%s: duplicate key", strings.Join(append(path, key), "/"))
			}
			seen[key] = true
			if err := walkJSONValue(dec, append(path, key)); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case json.Delim('['):
		for i := 0; dec.More(); i++ {
			if err := walkJSONValue(dec, append(path, strconv.Itoa(i))); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}

// decodeYAML validates YAML bytes against the schema of kind, then decodes them into out with no
// unknown field.
func decodeYAML(k Kind, data []byte, out any) error {
	var generic any
	if err := yaml.Unmarshal(data, &generic); err != nil {
		return fmt.Errorf("parse YAML: %w", err)
	}
	if generic == nil {
		return errors.New("empty document")
	}
	asJSON, err := json.Marshal(generic)
	if err != nil {
		return fmt.Errorf("convert YAML to JSON: %w", err)
	}
	if err := validateJSON(k, asJSON); err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("decode YAML: %w", err)
	}
	return nil
}

// checkVersion fails unless v is a semantic version without the v prefix. The schema pattern already
// refuses most bad values. semver is the rule that the comparisons of the pipeline use, so it decides.
func checkVersion(field, v string) error {
	if !semver.IsValid("v"+v) || semver.Canonical("v"+v) != "v"+v {
		return fmt.Errorf("%s: %q is not a semantic version", field, v)
	}
	return nil
}
