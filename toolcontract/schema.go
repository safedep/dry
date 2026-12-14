package toolcontract

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Kind names one output of the contract.
type Kind string

// The outputs of the contract.
const (
	KindVersion    Kind = "version"
	KindReport     Kind = "report"
	KindConfigShow Kind = "config_show"
)

// schemaFiles maps each output to its embedded JSON Schema file. The name of
// a file is no part of the API, so a caller names the output and not the
// file.
var schemaFiles = map[Kind]string{
	KindVersion:    "version.schema.json",
	KindReport:     "report.schema.json",
	KindConfigShow: "config-show.schema.json",
}

// ErrInvalidOutput is the error of a decode of an output that is not valid
// JSON or fails its schema.
var ErrInvalidOutput = errors.New("toolcontract: the output does not match the contract")

// kindTypes are the types that each output decodes into.
var kindTypes = map[Kind]reflect.Type{
	KindVersion:    reflect.TypeFor[Version](),
	KindReport:     reflect.TypeFor[Report](),
	KindConfigShow: reflect.TypeFor[ConfigShow](),
}

// MaxOutputSize is the largest output, in bytes, that Validate and each
// decode take. A tool prints a few kilobytes. A reader that captures the
// stdout of a tool stops at this size, as the conformance harness does.
const MaxOutputSize = 4 << 20

//go:embed *.schema.json
var schemaFS embed.FS

var compileSchemas = sync.OnceValues(func() (map[Kind]*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	ids := map[Kind]string{}
	for _, k := range []Kind{KindVersion, KindReport, KindConfigShow} {
		raw, err := SchemaJSON(k)
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", k, err)
		}
		id, _ := doc.(map[string]any)["$id"].(string)
		if err := c.AddResource(id, doc); err != nil {
			return nil, fmt.Errorf("add %s: %w", k, err)
		}
		ids[k] = id
	}
	out := map[Kind]*jsonschema.Schema{}
	for k, id := range ids {
		s, err := c.Compile(id)
		if err != nil {
			return nil, fmt.Errorf("compile %s: %w", k, err)
		}
		out[k] = s
	}
	return out, nil
})

// SchemaJSON returns the JSON Schema of one output.
func SchemaJSON(k Kind) ([]byte, error) {
	name, ok := schemaFiles[k]
	if !ok {
		return nil, fmt.Errorf("toolcontract: no schema %s", k)
	}
	return schemaFS.ReadFile(name)
}

// Validate checks data, one JSON document, against the schema of k. A field
// that the schema does not name passes, because a tool adds fields within a
// major. A key that appears twice in one object fails, because the schema
// check and the decode would read different values.
func Validate(k Kind, data []byte) error {
	all, err := compileSchemas()
	if err != nil {
		return err
	}
	s, ok := all[k]
	if !ok {
		return fmt.Errorf("toolcontract: no schema %s", k)
	}
	if len(data) > MaxOutputSize {
		return fmt.Errorf("%w: %s: larger than %d bytes", ErrInvalidOutput, k, MaxOutputSize)
	}
	if err := rejectDuplicateKeys(data, kindTypes[k]); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidOutput, k, err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidOutput, k, err)
	}
	if err := s.Validate(doc); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidOutput, k, err)
	}
	return nil
}

// DecodeVersion validates and decodes the output of "<tool> version -o json".
func DecodeVersion(data []byte) (Version, error) {
	var v Version
	return v, decode(KindVersion, data, &v)
}

// DecodeReport validates and decodes a report. It takes a field that Report
// does not name, and checks each field that it names.
func DecodeReport(data []byte) (Report, error) {
	var r Report
	return r, decode(KindReport, data, &r)
}

// DecodeConfigShow validates and decodes the output of
// "<tool> config show --origin -o json".
func DecodeConfigShow(data []byte) (ConfigShow, error) {
	var c ConfigShow
	return c, decode(KindConfigShow, data, &c)
}

func decode(k Kind, data []byte, out any) error {
	if err := Validate(k, data); err != nil {
		return err
	}
	// A number in a field of type any, such as ConfigKey.Value, decodes as
	// a json.Number. A float64 loses the digits of an integer above 2^53.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidOutput, k, err)
	}
	return nil
}

// rejectDuplicateKeys fails when an object of data names one key twice, and
// when a key of an object that decodes into a struct of the contract differs
// from the name of a field only in case. encoding/json matches a name with no
// regard to case, so the schema would pass "Wrote" as an extra property and
// the decode would fill the field Wrote with data that the schema did not
// check. An object that a tool owns, such as tool_data, can hold any key.
func rejectDuplicateKeys(data []byte, target reflect.Type) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := walkJSONValue(dec, nil, target); err != nil {
		return err
	}
	if _, err := dec.Token(); err == nil {
		return errors.New("more than one JSON document")
	}
	return nil
}

// fieldOf returns the type of the field of the struct t that has the JSON
// name key. ok is false when no field has that name.
func fieldOf(t reflect.Type, key string) (reflect.Type, bool) {
	for i := range t.NumField() {
		if strings.Split(t.Field(i).Tag.Get("json"), ",")[0] == key {
			return t.Field(i).Type, true
		}
	}
	return nil, false
}

// foldsToField reports whether key differs from a field name of the struct
// t only in case.
func foldsToField(t reflect.Type, key string) bool {
	for i := range t.NumField() {
		if strings.EqualFold(strings.Split(t.Field(i).Tag.Get("json"), ",")[0], key) {
			return true
		}
	}
	return false
}

// elem gives the struct type behind a pointer or a slice, or nil for a type
// that holds data of a tool, such as json.RawMessage, a map or any.
func elem(t reflect.Type) reflect.Type {
	for t != nil && (t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice) {
		if t == reflect.TypeFor[json.RawMessage]() {
			return nil
		}
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	return t
}

// walkJSONValue reads one value. target is the struct that the value decodes
// into, or nil.
func walkJSONValue(dec *json.Decoder, path []string, target reflect.Type) error {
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
			var child reflect.Type
			if t := elem(target); t != nil {
				ft, ok := fieldOf(t, key)
				if !ok && foldsToField(t, key) {
					return fmt.Errorf("/%s: the key differs from the name of a field only in case", strings.Join(append(path, key), "/"))
				}
				child = ft
			}
			if err := walkJSONValue(dec, append(path, key), child); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	case json.Delim('['):
		for i := 0; dec.More(); i++ {
			if err := walkJSONValue(dec, append(path, strconv.Itoa(i)), target); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}
