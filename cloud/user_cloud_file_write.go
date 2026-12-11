package cloud

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"

	"github.com/safedep/dry/cloud/endpointidentity"
	"github.com/safedep/dry/safefile"
)

// userCloudFileHeader is the comment at the start of a new user cloud file.
const userCloudFileHeader = "The SafeDep CLI writes this file. Do not edit it."

// WriteUserCloudFile sets cloud.tenant and cloud.key_storage in the user
// cloud file, so that every SafeDep tool finds the tenant and the
// credential. storage is where the sign-in saved the credential. It is the
// one writer of the file.
//
// The write keeps every other key, every comment and the version of the
// file, because setup records more keys there. A file with no key, such as
// an empty file or a file of comments, gets version 1 and a header comment
// above its old comments. A null document and a null cloud key count as
// empty mappings, as they do for the reader.
//
// The write encodes the file again. It does not keep the format: blank
// lines between keys, the indentation (it writes 2 spaces), the style of
// a scalar, CRLF line ends (it writes LF), a byte order mark and a ---
// marker at the start of the document can change or go away.
// The write replaces the file in one step and gives it the mode 0600. It
// reads through a symlink at the path, as ReadUserCloudFile does, but it
// writes to the path. The rename replaces the link and never writes through
// it, so a link cannot make a process with more rights change the target.
//
// It does not replace a file that ReadUserCloudFile refuses, a file with
// more than one YAML document, a file where the edit would replace a value
// that has a YAML anchor, or a file whose edit the tools would not read. A
// guess at the content can hide the credential that the user saved.
// After the edit, it decodes the new content as ReadUserCloudFile does, and
// it refuses to write unless the result gives tenant and storage back. Such
// an error wraps ErrInvalidUserCloudFile, names the file and never quotes
// its content, because a person can paste an API key into the file.
//
// It does not check the mode of the machine. On a managed endpoint the
// shared managed file decides, and a user cloud file must not link the
// machine. A caller must check managed.Detect first and must not call this
// function on a managed endpoint.
func WriteUserCloudFile(tenant string, storage KeyStorage) error {
	if strings.TrimSpace(tenant) == "" {
		return errors.New("cloud: no tenant for the user cloud file")
	}
	if tenant != strings.TrimSpace(tenant) {
		return errors.New("cloud: the tenant for the user cloud file has white space at the start or the end")
	}
	if storage != KeyStorageKeychain && storage != KeyStorageFile {
		return fmt.Errorf("cloud: unknown key storage %q", storage)
	}

	return setUserCloudValues("tenant and key storage",
		func(f *UserCloudFile) { f.Tenant, f.KeyStorage = tenant, storage },
		cloudValue{"tenant", tenant}, cloudValue{"key_storage", string(storage)})
}

// WriteUserCloudEndpointID sets cloud.endpoint_id in the user cloud file, so
// that every SafeDep tool of the user checks in as the endpoint id, also a
// tool that a scheduler starts with no SAFEDEP_ENDPOINT_ID. See
// ReadUserEndpointID. id must pass endpointidentity.ValidateEndpointID.
//
// The write keeps every other key and comment, and refuses the same files,
// as WriteUserCloudFile does. It does not check the mode of the machine
// either. A caller must check managed.Detect first.
func WriteUserCloudEndpointID(id string) error {
	if err := endpointidentity.ValidateEndpointID(id); err != nil {
		return fmt.Errorf("cloud: the endpoint id for the user cloud file: %w", err)
	}
	return setUserCloudValues("endpoint id",
		func(f *UserCloudFile) { f.EndpointID = id },
		cloudValue{"endpoint_id", id})
}

// cloudValue is a key under cloud in the user cloud file and its value.
type cloudValue struct {
	key, value string
}

// setUserCloudValues sets values under cloud in the user cloud file. set
// makes the same change to what the tools read from the file before the
// edit, and the edit must give that result back, so a key that the write
// does not set stays as the tools read it. what names the new values in the
// error of an edit that the tools would not read.
func setUserCloudValues(what string, set func(*UserCloudFile), values ...cloudValue) error {
	path, err := UserCloudFilePath()
	if err != nil {
		return err
	}

	want := UserCloudFile{KeyStorage: KeyStorageKeychain}
	existing, err := readUserCloudFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		old, err := decodeUserCloudFile(path, existing)
		if err != nil {
			return err
		}
		want = old
	}
	set(&want)

	data, err := editUserCloudFile(existing, values...)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalidUserCloudFile, path, err)
	}
	if err := checkUserCloudFileEdit(path, data, what, want); err != nil {
		return err
	}

	if _, err := safefile.MkdirPrivate(filepath.Dir(path)); err != nil {
		return fmt.Errorf("cloud: failed to create the folder of %s: %w", path, err)
	}
	if err := safefile.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("cloud: failed to write %s: %w", path, err)
	}
	return nil
}

// checkUserCloudFileEdit returns an error unless the tools read want from
// data. The edit is valid YAML for the encoder of the edit, but an alias can
// lose its anchor, and the decoder of the tools drops every field of a file
// with a key such as 00. The tools would then miss the credential.
func checkUserCloudFileEdit(path string, data []byte, what string, want UserCloudFile) error {
	if len(data) > maxUserCloudFileSize {
		return fmt.Errorf("%w: the edit of %s is larger than %d bytes", ErrInvalidUserCloudFile, path, maxUserCloudFileSize)
	}
	got, err := decodeUserCloudFile("the edit of "+path, data)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: the SafeDep tools do not read the new %s from the edit of %s",
			ErrInvalidUserCloudFile, what, path)
	}
	return nil
}

// yamlLine matches the line that the YAML library of the edit puts at the
// start of a syntax error.
var yamlLine = regexp.MustCompile(`^yaml: line (\d+):`)

// editFault returns the error of a file that the edit cannot parse. It
// gives the line when the YAML library names one, and drops the rest of
// its text. That text can name an anchor or a tag of the file, and a person
// can paste an API key into the file.
func editFault(err error) error {
	if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
		return fmt.Errorf("the edit cannot parse the file at line %s", m[1])
	}
	return errors.New("the edit cannot parse the file")
}

// editUserCloudFile returns the YAML document with values set under cloud.
// An empty document becomes a new file with version 1. Every other key and
// comment stays. A file with a second document is an error, because the edit
// keeps only the first.
func editUserCloudFile(existing []byte, values ...cloudValue) ([]byte, error) {
	var doc yamlv3.Node
	dec := yamlv3.NewDecoder(bytes.NewReader(existing))
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, editFault(err)
	}
	var next yamlv3.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, editFault(err)
		}
		return nil, errors.New("the file has more than one YAML document")
	}
	if doc.Kind == 0 {
		doc = yamlv3.Node{
			Kind:        yamlv3.DocumentNode,
			HeadComment: newFileHeadComment(existing),
			Content:     []*yamlv3.Node{{Kind: yamlv3.MappingNode}},
		}
	}
	if len(doc.Content) == 1 {
		nullToMapping(doc.Content[0], &doc.HeadComment)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yamlv3.MappingNode {
		return nil, errors.New("the file is not a YAML mapping")
	}
	root := doc.Content[0]
	if mappingValue(root, "version") == nil {
		if err := setScalar(root, "version", "!!int", "1"); err != nil {
			return nil, err
		}
	}
	cloudNode := mappingValue(root, "cloud")
	if cloudNode == nil {
		cloudNode = &yamlv3.Node{Kind: yamlv3.MappingNode}
		root.Content = append(root.Content, &yamlv3.Node{Kind: yamlv3.ScalarNode, Value: "cloud"}, cloudNode)
	}
	nullToMapping(cloudNode, &mappingKey(root, "cloud").LineComment)
	if cloudNode.Kind != yamlv3.MappingNode {
		return nil, errors.New("cloud is not a YAML mapping")
	}
	for _, v := range values {
		if err := setScalar(cloudNode, v.key, "!!str", v.value); err != nil {
			return nil, err
		}
	}

	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	// The tree holds the content of the file, so the error of the encoder
	// can quote it. The fixed text keeps that content out of the error.
	if err := errors.Join(enc.Encode(&doc), enc.Close()); err != nil {
		return nil, errors.New("the edit cannot encode the file")
	}
	return buf.Bytes(), nil
}

// newFileHeadComment returns the head comment of a file that holds no YAML
// node. The decoder drops the comments of such a file, so the head comment
// keeps them below the header.
func newFileHeadComment(existing []byte) string {
	old := strings.TrimPrefix(string(existing), "\ufeff")
	old = strings.TrimSpace(strings.ReplaceAll(old, "\r\n", "\n"))
	switch {
	case old == "":
		return userCloudFileHeader
	case strings.HasPrefix(old, "# "+userCloudFileHeader):
		return old
	default:
		return userCloudFileHeader + "\n\n" + old
	}
}

// nullToMapping makes a null node an empty mapping and keeps its comments.
// The reader reads a null document and a null cloud key as empty, so the
// writer must not refuse them. The encoder puts the line comment of an
// empty mapping on the next key, so the line comment moves to lineComment.
func nullToMapping(n *yamlv3.Node, lineComment *string) {
	if n.Kind != yamlv3.ScalarNode || n.ShortTag() != "!!null" {
		return
	}
	if n.LineComment != "" {
		*lineComment = strings.TrimSpace(*lineComment + "\n" + n.LineComment)
	}
	*n = yamlv3.Node{Kind: yamlv3.MappingNode, HeadComment: n.HeadComment, FootComment: n.FootComment}
}

func mappingValue(m *yamlv3.Node, key string) *yamlv3.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mappingKey(m *yamlv3.Node, key string) *yamlv3.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i]
		}
	}
	return nil
}

// setScalar sets the value of key in m. It refuses to replace a node with an
// anchor. The new node has no anchor, so an alias of the old node would
// resolve to another anchor of the same name. Another key would then change
// its value with no error.
func setScalar(m *yamlv3.Node, key, tag, value string) error {
	if v := mappingValue(m, key); v != nil {
		if v.Anchor != "" {
			return fmt.Errorf("the edit cannot replace the value of %s, because it has a YAML anchor", key)
		}
		*v = yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: tag, Value: value, HeadComment: v.HeadComment, LineComment: v.LineComment}
		return nil
	}
	m.Content = append(m.Content,
		&yamlv3.Node{Kind: yamlv3.ScalarNode, Value: key},
		&yamlv3.Node{Kind: yamlv3.ScalarNode, Tag: tag, Value: value})
	return nil
}
