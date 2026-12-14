package managed

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
	"howett.net/plist"
)

// The YAML file and the property list of the macOS profile decode into one
// tree, and one validator reads the tree. So both forms of the file follow
// the same rules.

type nodeKind int

const (
	kindNull nodeKind = iota
	kindMap
	kindList
	kindScalar
)

// node is one value of a document. A scalar holds a string, an int64, a
// bool, a float64, timestamp or otherScalar. text is the scalar as the file
// writes it.
type node struct {
	kind  nodeKind
	line  int // the line in a YAML file. A property list has no lines, so it is 0.
	keys  []string
	vals  []*node
	keyAt []int // the line of each key
	items []*node
	value any
	text  string
}

// otherScalar is a scalar of a type that no key takes, such as a date of a
// property list.
type otherScalar struct{}

// timestamp is a YAML timestamp, such as 2026-01-01. Only a key that takes
// text reads it, as its text in the file.
type timestamp struct{}

// maxDepth limits the nesting of a document. The deepest key of version 1 is
// at depth 3, so a deeper document is not valid, and the limit keeps a hostile
// file from a deep recursion.
const maxDepth = 16

// fault is a problem at one place of a document. key is the dotted path. The
// reason never quotes a value, because a person can paste a secret into the
// file.
type fault struct {
	line   int
	key    string
	reason string
}

func (f *fault) Error() string { return f.reason }

func tooLarge(line int, path string) error {
	return &fault{line: line, key: path, reason: "is nested too deep or holds too many values"}
}

func twice(line int, path string) error {
	return &fault{line: line, key: path, reason: "appears twice"}
}

func notAMap(line int, path string) error {
	return &fault{line: line, key: path, reason: "is not a map of keys"}
}

// isTimestamp reports whether the YAML library reads n as a time. The JSON
// Schema check reads the file with the same library, and it refuses a
// timestamp that does not decode.
func isTimestamp(n *yaml.Node) bool {
	var t time.Time
	return n.Decode(&t) == nil
}

// yamlLine finds the line of a parse error of the YAML library. The rest of
// the text of the library can quote the file, so it is dropped.
var yamlLine = regexp.MustCompile(`^yaml: line ([0-9]+):`)

// maxNodes limits the values of a document. A YAML alias can repeat a large
// value many times, so the limit keeps a hostile file from a large tree.
const maxNodes = 10000

// yamlReader builds a tree from a YAML document. The shared managed file
// refuses a YAML alias, a merge key, a key that is not a string and a second
// document. The user cloud file follows the YAML library of
// cloud.ReadUserCloudFile: it resolves an alias and a merge key, skips a key
// that is not a string, and reads the first document only.
type yamlReader struct {
	lenient bool
	nodes   int
}

// decodeYAML reads one YAML document into a tree. An empty document gives a
// nil tree.
func decodeYAML(data []byte, lenient bool) (*node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, yamlSyntaxFault(err)
	}
	if !lenient {
		var next yaml.Node
		switch err := dec.Decode(&next); {
		case errors.Is(err, io.EOF):
		case err != nil:
			return nil, yamlSyntaxFault(err)
		default:
			return nil, &fault{line: next.Line, reason: "holds more than one YAML document"}
		}
	}
	r := &yamlReader{lenient: lenient}
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return nil, nil
		}
		return r.read(doc.Content[0], "", 0)
	}
	return r.read(&doc, "", 0)
}

func yamlSyntaxFault(err error) error {
	if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
		line, _ := strconv.Atoi(m[1])
		return &fault{line: line, reason: "is not valid YAML"}
	}
	return &fault{reason: "is not valid YAML"}
}

func (r *yamlReader) read(n *yaml.Node, path string, depth int) (*node, error) {
	r.nodes++
	if depth > maxDepth || r.nodes > maxNodes {
		return nil, tooLarge(n.Line, path)
	}
	switch n.Kind {
	case yaml.AliasNode:
		if !r.lenient || n.Alias == nil {
			return nil, &fault{line: n.Line, key: path, reason: "is a YAML alias, which the file does not allow"}
		}
		return r.read(n.Alias, path, depth+1)
	case yaml.MappingNode:
		return r.mapping(n, path, depth)
	case yaml.SequenceNode:
		out := &node{kind: kindList, line: n.Line}
		for i, item := range n.Content {
			c, err := r.read(item, fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return nil, err
			}
			out.items = append(out.items, c)
		}
		return out, nil
	case yaml.ScalarNode:
		return yamlScalar(n), nil
	}
	return nil, &fault{line: n.Line, key: path, reason: "is not a YAML value that the file allows"}
}

func (r *yamlReader) mapping(n *yaml.Node, path string, depth int) (*node, error) {
	out := &node{kind: kindMap, line: n.Line}
	seen := map[string]bool{}
	var merged []*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if r.lenient && k.Kind == yaml.ScalarNode && k.ShortTag() == "!!merge" {
			merged = append(merged, v)
			continue
		}
		if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" {
			if r.lenient {
				continue
			}
			return nil, &fault{line: k.Line, key: path, reason: "has a key that is not a string"}
		}
		child := join(path, k.Value)
		if seen[k.Value] {
			return nil, twice(k.Line, child)
		}
		seen[k.Value] = true
		c, err := r.read(v, child, depth+1)
		if err != nil {
			return nil, err
		}
		out.keys = append(out.keys, k.Value)
		out.keyAt = append(out.keyAt, k.Line)
		out.vals = append(out.vals, c)
	}
	// A key of the map wins over the same key of a merged map, as YAML
	// defines a merge key.
	for _, m := range merged {
		src, err := r.read(m, path, depth+1)
		if err != nil {
			return nil, err
		}
		sources := []*node{src}
		if src.kind == kindList {
			sources = src.items
		}
		for _, s := range sources {
			if s.kind != kindMap {
				continue
			}
			for i, k := range s.keys {
				if !seen[k] {
					seen[k] = true
					out.keys = append(out.keys, k)
					out.keyAt = append(out.keyAt, s.keyAt[i])
					out.vals = append(out.vals, s.vals[i])
				}
			}
		}
	}
	return out, nil
}

func yamlScalar(n *yaml.Node) *node {
	out := &node{kind: kindScalar, line: n.Line, text: n.Value}
	switch n.ShortTag() {
	case "!!null":
		out.kind = kindNull
	case "!!str":
		out.value = n.Value
	case "!!bool":
		var b bool
		if n.Decode(&b) == nil {
			out.value = b
		} else {
			out.value = otherScalar{}
		}
	case "!!int":
		var i int64
		if n.Decode(&i) == nil {
			out.value = i
		} else {
			out.value = otherScalar{}
		}
	case "!!float":
		var f float64
		if n.Decode(&f) == nil {
			out.value = f
		} else {
			out.value = otherScalar{}
		}
	case "!!timestamp":
		out.value = otherScalar{}
		if isTimestamp(n) {
			out.value = timestamp{}
		}
	case "!!binary":
		// The YAML library and the JSON Schema read the decoded bytes as a
		// string, so the reader does too. Bytes that are not UTF-8 are no
		// text.
		var s string
		if n.Decode(&s) == nil && utf8.ValidString(s) {
			out.value, out.text = s, s
		} else {
			out.value = otherScalar{}
		}
	default:
		out.value = otherScalar{}
	}
	return out
}

// decodePlist reads an XML or a binary property list into a tree. The error
// of the library can quote the file, so it is dropped. A property list has no
// lines, so a fault names only the key.
func decodePlist(data []byte) (tree *node, err error) {
	// The parser reads a file that the MDM wrote, and a panic in it must not
	// stop the tool. The tool then drops the cloud layer.
	defer func() {
		if r := recover(); r != nil {
			tree, err = nil, errBadPlist
		}
	}()
	if bytes.HasPrefix(data, []byte("bplist")) {
		if err := checkBinaryPlist(data); err != nil {
			return nil, err
		}
	}
	var v any
	format, perr := plist.Unmarshal(data, &v)
	if perr != nil {
		return nil, errBadPlist
	}
	if format != plist.XMLFormat && format != plist.BinaryFormat {
		return nil, &fault{reason: "is not an XML or a binary property list"}
	}
	if format == plist.XMLFormat {
		if err := checkXMLPlistKeys(data); err != nil {
			return nil, err
		}
	}
	nodes := 0
	return fromPlist(v, "", 0, &nodes)
}

// fromPlist counts the values in nodes, so a property list has the limit of
// a YAML document.
func fromPlist(v any, path string, depth int, nodes *int) (*node, error) {
	*nodes++
	if depth > maxDepth || *nodes > maxNodes {
		return nil, tooLarge(0, path)
	}
	switch x := v.(type) {
	case map[string]any:
		out := &node{kind: kindMap}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			c, err := fromPlist(x[k], join(path, k), depth+1, nodes)
			if err != nil {
				return nil, err
			}
			out.keys = append(out.keys, k)
			out.keyAt = append(out.keyAt, 0)
			out.vals = append(out.vals, c)
		}
		return out, nil
	case []any:
		out := &node{kind: kindList}
		for i, item := range x {
			c, err := fromPlist(item, fmt.Sprintf("%s[%d]", path, i), depth+1, nodes)
			if err != nil {
				return nil, err
			}
			out.items = append(out.items, c)
		}
		return out, nil
	case string:
		return &node{kind: kindScalar, value: x, text: x}, nil
	case bool:
		return &node{kind: kindScalar, value: x, text: strconv.FormatBool(x)}, nil
	case int64:
		return &node{kind: kindScalar, value: x, text: strconv.FormatInt(x, 10)}, nil
	case uint64:
		if x > math.MaxInt64 {
			return &node{kind: kindScalar, value: otherScalar{}}, nil
		}
		return &node{kind: kindScalar, value: int64(x), text: strconv.FormatUint(x, 10)}, nil
	case float64:
		return &node{kind: kindScalar, value: x, text: strconv.FormatFloat(x, 'g', -1, 64)}, nil
	case float32:
		return &node{kind: kindScalar, value: float64(x), text: strconv.FormatFloat(float64(x), 'g', -1, 32)}, nil
	}
	return &node{kind: kindScalar, value: otherScalar{}}, nil
}

// plainKey matches a key that an error, the log and the check-in may name. A
// key with other characters can be a secret that a person pasted in the
// wrong place, so a path names it as "?". A secret can also look like a
// plain name, so a name with a run of 8 or more hex digits shows as "?" too.
var (
	plainKey  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	secretRun = regexp.MustCompile(`[0-9a-f]{8,}`)
)

func join(path, key string) string {
	if !plainKey.MatchString(key) || secretRun.MatchString(key) {
		key = "?"
	}
	if path == "" {
		return key
	}
	return path + "." + key
}
