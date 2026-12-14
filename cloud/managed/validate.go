package managed

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/safedep/dry/toolcontract"
)

// scope is the file that a document comes from. The user cloud file has the
// keys of version 1, less the keys that only IT may set.
type scope int

const (
	scopeManaged scope = iota
	scopeUser
)

// issueIgnoredKey: the user cloud file sets a key that only the shared
// managed file may set, or a key with a value that is not valid, such as a
// wrong type or a malformed tenant. The tools ignore the key, except
// cloud.tenant, which decides the mode as cloud.ReadUserCloudFile reads it.
// The code belongs in the registry of toolcontract, so that every sender
// spells it the same way. Its value must not change.
const issueIgnoredKey toolcontract.IssueCode = "IGNORED_KEY"

// managedOnly are the keys that only the shared managed file may set. Labels
// select policy overrides, and only IT may move an endpoint into one.
var managedOnly = map[string]bool{
	"distribution": true, "network": true, "support": true, "labels": true,
	"endpoint": true, "lock": true, "tools.binary": true, "cloud.endpoint_url": true,
}

// userOnly are the keys that only the user cloud file may set. In the shared
// managed file they are unknown keys, so a later version can add them there.
var userOnly = map[string]bool{"cloud.key_storage": true, "cloud.endpoint_id": true}

// checker reads a tree into a Document. Load reads with strict false: an
// unknown key is a warning and an unknown value of an enumerated key is an
// issue. Marshal reads with strict true, and both are faults.
//
// The user cloud file is lenient in one more way: a fault of a key is an
// issue, and the reader drops the key. cloud.ReadUserCloudFile decides
// whether that file is valid. See loadUser.
type checker struct {
	scope   scope
	strict  bool
	doc     Document
	issues  []toolcontract.Issue
	unknown []string

	hasVersion bool
}

// check validates the tree of a document. It returns the first fault, in the
// order of the file.
func check(tree *node, sc scope, strict bool) (*checker, error) {
	c := &checker{scope: sc, strict: strict}
	if tree == nil || tree.kind == kindNull {
		tree = &node{kind: kindMap}
	}
	if tree.kind != kindMap {
		return nil, notAMap(tree.line, "")
	}
	if err := c.root(tree); err != nil {
		return nil, err
	}
	if !c.hasVersion {
		if sc == scopeManaged {
			return nil, &fault{key: "version", reason: "is missing. Set version: 1"}
		}
		c.doc.Version = 1
	}
	if sc == scopeManaged && c.doc.CloudEnabled() && c.doc.Cloud.Tenant == "" {
		return nil, &fault{key: "cloud.tenant", reason: "is missing. The cloud link is on, so the file must name a tenant"}
	}
	return c, nil
}

// each calls fn for each key of the map n. A null value is a key that is not
// set, so fn does not see it. In the user cloud file, a fault of fn becomes
// an issue, and the key is dropped.
func (c *checker) each(n *node, path string, fn func(key, child string, v *node, line int) error) error {
	for i, k := range n.keys {
		v := n.vals[i]
		if v.kind == kindNull {
			continue
		}
		line := n.keyAt[i]
		if line == 0 {
			line = v.line
		}
		if err := c.soften(fn(k, join(path, k), v, line)); err != nil {
			return err
		}
	}
	return nil
}

// soften turns a fault of the user cloud file into an issue.
func (c *checker) soften(err error) error {
	var f *fault
	if err == nil || c.scope != scopeUser || c.strict || !errors.As(err, &f) {
		return err
	}
	c.issue(issueIgnoredKey, f.key+" "+f.reason+". The tools ignore the key")
	return nil
}

func (c *checker) issue(code toolcontract.IssueCode, detail string) {
	c.issues = append(c.issues, toolcontract.Issue{Code: code, Detail: detail})
}

func (c *checker) root(n *node) error {
	return c.each(n, "", func(k, path string, v *node, line int) error {
		if err := c.scoped(path, line); err != nil {
			return err
		}
		switch k {
		case "version":
			i, err := intValue(v, path)
			if err != nil {
				return err
			}
			if i != 1 {
				return &fault{line: v.line, key: path, reason: "is not 1. This version reads only version 1 of the file"}
			}
			c.doc.Version, c.hasVersion = 1, true
		case "min_cli_version":
			s, err := c.str(v, path, checkSemver)
			c.doc.MinCLIVersion = s
			return err
		case "cloud":
			return c.mapOf(v, path, c.cloud)
		case "endpoint":
			return c.mapOf(v, path, c.endpoint)
		case "labels":
			return c.labels(v, path, line)
		case "use_cases":
			return c.useCases(v, path)
		case "tools":
			return c.tools(v, path)
		case "distribution":
			return c.mapOf(v, path, c.distribution)
		case "network":
			return c.mapOf(v, path, c.network)
		case "support":
			return c.mapOf(v, path, c.support)
		case "integrity":
			return c.mapOf(v, path, c.integrity)
		case "lock":
			return c.locks(v, path)
		default:
			return c.unknownKey(path, line)
		}
		return nil
	})
}

// scoped refuses a key that the scope of the document does not allow.
func (c *checker) scoped(path string, line int) error {
	if c.scope == scopeUser && managedOnly[path] {
		return &fault{line: line, key: path, reason: "is a key of the shared managed file only. The user cloud file cannot set it"}
	}
	return nil
}

// unknownKey records a key that version 1 does not know. path names the key
// only when it is a plain name, as join makes it, so a token that a person
// pasted as a key never reaches the log or the check-in.
func (c *checker) unknownKey(path string, line int) error {
	if c.strict {
		return &fault{line: line, key: path, reason: "is not a key of version 1 of the file"}
	}
	c.unknown = append(c.unknown, path)
	return nil
}

func (c *checker) mapOf(v *node, path string, fn func(k, path string, v *node, line int) error) error {
	if v.kind != kindMap {
		return notAMap(v.line, path)
	}
	return c.each(v, path, func(k, child string, cv *node, line int) error {
		if err := c.scoped(child, line); err != nil {
			return err
		}
		return fn(k, child, cv, line)
	})
}

func (c *checker) cloud(k, path string, v *node, line int) error {
	var err error
	switch k {
	case "enabled":
		c.doc.Cloud.Enabled, err = boolValue(v, path)
	case "tenant":
		if c.scope == scopeUser {
			return c.userTenant(v, path)
		}
		c.doc.Cloud.Tenant, err = c.str(v, path, checkTenant)
	case "endpoint_url":
		c.doc.Cloud.EndpointURL, err = c.str(v, path, func(s string) string { return checkURL(s, "https") })
	case "api_key_file":
		c.doc.Cloud.APIKeyFile, err = c.str(v, path, checkAbsolutePath)
	case "stale_after":
		c.doc.Cloud.StaleAfter, err = c.str(v, path, func(s string) string {
			if _, perr := parseStaleAfter(s); perr != nil {
				return perr.Error()
			}
			return ""
		})
	default:
		return c.cloudScoped(path, line)
	}
	return err
}

// userTenant reads the tenant of the user cloud file as
// cloud.ReadUserCloudFile does: with no white space at the start or the end,
// and a blank tenant is no tenant. A tenant that is not a tenant domain is an
// issue and stays, so that Load and Detect agree on user mode.
func (c *checker) userTenant(v *node, path string) error {
	s, err := textValue(v, path)
	if err != nil {
		return err
	}
	s = strings.TrimSpace(s)
	if s != "" {
		if r := checkTenant(s); r != "" {
			c.issue(issueIgnoredKey, path+" "+r)
		}
	}
	c.doc.Cloud.Tenant = s
	return nil
}

// cloudScoped reads a key of cloud that only the user cloud file has, or a
// key that version 1 does not know. In the user cloud file, loadUser reads
// the key storage and the endpoint id with the decoder of
// cloud.ReadUserCloudFile and reports a fault of them, so the checker skips
// them there. A second check would report one fault twice.
func (c *checker) cloudScoped(path string, line int) error {
	switch {
	case !userOnly[path]:
		return c.unknownKey(path, line)
	case c.scope == scopeUser:
		return nil
	case c.strict:
		return &fault{line: line, key: path, reason: "is a key of the user cloud file only"}
	}
	return c.unknownKey(path, line)
}

func (c *checker) endpoint(k, path string, v *node, line int) error {
	if k != "asset_tag" {
		return c.unknownKey(path, line)
	}
	s, err := textValue(v, path)
	if err != nil {
		return err
	}
	if r := checkText(s, 256); r != "" {
		return &fault{line: v.line, key: path, reason: r}
	}
	c.doc.Endpoint.AssetTag = s
	return nil
}

func (c *checker) labels(v *node, path string, keyLine int) error {
	if v.kind != kindMap {
		return &fault{line: v.line, key: path, reason: "is not a map of labels"}
	}
	labels := map[string]string{}
	err := c.each(v, path, func(k, child string, lv *node, line int) error {
		value, err := textValue(lv, child)
		if err != nil {
			return err
		}
		if r := checkLabel(k, value); r != "" {
			return &fault{line: line, key: child, reason: r}
		}
		labels[k] = value
		return nil
	})
	if err != nil {
		return err
	}
	if len(labels) > maxFileLabels {
		return &fault{line: keyLine, key: path, reason: fmt.Sprintf("has more than %d labels", maxFileLabels)}
	}
	if len(labels) > 0 {
		c.doc.Labels = labels
	}
	return nil
}

func (c *checker) useCases(v *node, path string) error {
	if v.kind != kindMap {
		return &fault{line: v.line, key: path, reason: "is not a map of use cases"}
	}
	out := map[string]UseCase{}
	err := c.each(v, path, func(id, child string, uv *node, line int) error {
		if !useCaseID.MatchString(id) {
			return &fault{line: line, key: child, reason: "is not a use case id: a lower case letter, then 1 to 40 lower case letters, digits or _"}
		}
		var uc UseCase
		err := c.mapOf(uv, child, func(k, p string, fv *node, fl int) error {
			if k != "enabled" {
				return c.unknownKey(p, fl)
			}
			var err error
			uc.Enabled, err = boolValue(fv, p)
			return err
		})
		out[id] = uc
		return err
	})
	if err != nil {
		return err
	}
	if len(out) > 0 {
		c.doc.UseCases = out
	}
	return nil
}

func (c *checker) tools(v *node, path string) error {
	if v.kind != kindMap {
		return &fault{line: v.line, key: path, reason: "is not a map of tools"}
	}
	out := map[string]Tool{}
	err := c.each(v, path, func(name, child string, tv *node, line int) error {
		if !toolName.MatchString(name) {
			return &fault{line: line, key: child, reason: "is not a tool name: a lower case letter, then 1 to 30 lower case letters, digits or -"}
		}
		if tv.kind != kindMap {
			return notAMap(tv.line, child)
		}
		var t Tool
		err := c.each(tv, child, func(k, p string, fv *node, fl int) error {
			if c.scope == scopeUser && managedOnly["tools."+k] {
				return &fault{line: fl, key: p, reason: "is a key of the shared managed file only. The user cloud file cannot set it"}
			}
			var err error
			switch k {
			case "cloud":
				t.Cloud, err = boolValue(fv, p)
			case "setup":
				t.Setup, err = c.enum(fv, p, SetupManaged, SetupOff)
			case "binary":
				t.Binary, err = c.str(fv, p, checkAbsolutePath)
			default:
				err = c.unknownKey(p, fl)
			}
			return err
		})
		out[name] = t
		return err
	})
	if err != nil {
		return err
	}
	if len(out) > 0 {
		c.doc.Tools = out
	}
	return nil
}

func (c *checker) distribution(k, path string, v *node, line int) error {
	var err error
	switch k {
	case "channel":
		c.doc.Distribution.Channel, err = c.enum(v, path, ChannelStable)
	case "suite":
		c.doc.Distribution.Suite, err = c.str(v, path, func(s string) string {
			if !suiteVersion.MatchString(s) {
				return "must be a suite version, such as 26.11.412, or stable"
			}
			return ""
		})
	default:
		return c.unknownKey(path, line)
	}
	return err
}

func (c *checker) network(k, path string, v *node, line int) error {
	var err error
	switch k {
	case "proxy":
		c.doc.Network.Proxy, err = c.str(v, path, func(s string) string {
			return checkURL(s, "http", "https", "socks5", "socks5h")
		})
	case "ca_file":
		c.doc.Network.CAFile, err = c.str(v, path, checkAbsolutePath)
	default:
		return c.unknownKey(path, line)
	}
	return err
}

func (c *checker) support(k, path string, v *node, line int) error {
	var err error
	switch k {
	case "contact":
		var s string
		if s, err = textValue(v, path); err == nil {
			if r := checkText(s, 256); r != "" {
				return &fault{line: v.line, key: path, reason: r}
			}
			c.doc.Support.Contact = s
		}
	case "url":
		c.doc.Support.URL, err = c.str(v, path, func(s string) string { return checkURL(s, "https", "http") })
	default:
		return c.unknownKey(path, line)
	}
	return err
}

func (c *checker) integrity(k, path string, v *node, line int) error {
	if k != "response" {
		return c.unknownKey(path, line)
	}
	var err error
	c.doc.Integrity.Response, err = c.enum(v, path, ResponseRepair, ResponseReport)
	return err
}

func (c *checker) locks(v *node, path string) error {
	if v.kind != kindList {
		return &fault{line: v.line, key: path, reason: "is not a list of locks"}
	}
	for i, item := range v.items {
		p := fmt.Sprintf("%s[%d]", path, i)
		if item.kind != kindMap {
			return &fault{line: item.line, key: p, reason: "is not a map with a path"}
		}
		var l Lock
		unknown := false
		err := c.each(item, p, func(k, kp string, fv *node, fl int) error {
			var err error
			switch k {
			case "path":
				l.Path, err = c.str(fv, kp, func(s string) string {
					if !contractPath.MatchString(s) {
						return "is not a path of the policy contract, such as package_admission.cooldown.min_age"
					}
					return ""
				})
			case "effect":
				l.Effect, err = c.lockEffect(fv, kp)
			default:
				unknown = true
				err = c.unknownKey(kp, fl)
			}
			return err
		})
		if err != nil {
			return err
		}
		if l.Path == "" {
			return &fault{line: item.line, key: p + ".path", reason: "is missing"}
		}
		// A newer version can allow an effect on another path. This version
		// cannot apply it there, so the entry locks the whole path. A fault
		// would drop every lock of the file.
		if l.Effect != "" && l.Path != packageRulesPath {
			if c.strict {
				return &fault{line: item.line, key: p + ".effect", reason: "is allowed only on " + packageRulesPath}
			}
			c.issue(toolcontract.IssueUnsupportedValue, p+".effect is not allowed on this path in this version, so the lock holds the whole path")
			l.Effect = ""
		}
		// A key that this version does not know can narrow the effect, so
		// the entry locks the whole path.
		if unknown {
			l.Effect = ""
		}
		c.doc.Lock = append(c.doc.Lock, l)
	}
	return nil
}

// lockEffect reads the effect of a lock. An effect that this version does
// not know leaves no effect, so the entry locks the whole path: a tool that
// cannot honour an entry drops the cloud value at its path.
func (c *checker) lockEffect(v *node, path string) (string, error) {
	s, err := c.str(v, path, func(string) string { return "" })
	// An empty effect is no effect, as a missing key is.
	if err != nil || s == LockEffectTrust || s == "" {
		return s, err
	}
	if c.strict {
		return "", &fault{line: v.line, key: path, reason: "must be " + LockEffectTrust}
	}
	c.issue(toolcontract.IssueUnsupportedValue, path+" has a value that this version does not know, so the lock holds the whole path")
	return "", nil
}

// str reads a string scalar and checks it with rule, which returns the
// reason of a fault or "".
func (c *checker) str(v *node, path string, rule func(string) string) (string, error) {
	s, ok := v.value.(string)
	if v.kind != kindScalar || !ok {
		return "", &fault{line: v.line, key: path, reason: "is not a string"}
	}
	if r := rule(s); r != "" {
		return "", &fault{line: v.line, key: path, reason: r}
	}
	return s, nil
}

// enum reads a string of an enumerated key. A value that this version does
// not know is an issue when the reader is lenient, so a newer file works with
// an older tool. The value stays in the document, and the accessor of the key
// leaves it to the caller.
func (c *checker) enum(v *node, path string, known ...string) (string, error) {
	s, err := c.str(v, path, func(s string) string {
		if s == "" {
			return "is empty"
		}
		return ""
	})
	if err != nil || slices.Contains(known, s) {
		return s, err
	}
	if c.strict {
		return "", &fault{line: v.line, key: path, reason: "has a value that this version does not know"}
	}
	c.issue(toolcontract.IssueUnsupportedValue, path+" has a value that this version does not know, so the entry does nothing")
	return s, nil
}

func intValue(v *node, path string) (int64, error) {
	i, ok := v.value.(int64)
	if v.kind != kindScalar || !ok {
		return 0, &fault{line: v.line, key: path, reason: "is not a whole number"}
	}
	return i, nil
}

func boolValue(v *node, path string) (*bool, error) {
	b, ok := v.value.(bool)
	if v.kind != kindScalar || !ok {
		return nil, &fault{line: v.line, key: path, reason: "is not true or false"}
	}
	return &b, nil
}

// textValue reads display text. A number, a boolean or a YAML timestamp reads
// as the text that the file writes, so a label such as tier: 1 or expiry:
// 2026-01-01 needs no quotes. The JSON Schema takes such a value as text too.
func textValue(v *node, path string) (string, error) {
	switch v.value.(type) {
	case string, int64, float64, bool, timestamp:
		if v.kind == kindScalar {
			return v.text, nil
		}
	}
	return "", &fault{line: v.line, key: path, reason: "is not a text value"}
}

func checkSemver(s string) string {
	if !isSemver(s) {
		return "is not a semantic version, such as 1.8.0"
	}
	return ""
}
