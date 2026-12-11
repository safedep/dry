package managed

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	specv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/policy/spec/v1"
	ctv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/controltower/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/safedep/dry/cloud/endpointsync"
)

// The label prefix of the shared managed file. The daemon adds it to each
// label of the file, so a person writes only the name.
const managedLabelPrefix = "managed/"

// apiRules are the rules of the SafeDep API that the file must meet, so that a
// tool never sends a value that the API refuses. They come from the
// buf.validate options of the API messages, so the reader and the API share
// one source.
type apiRules struct {
	labelKey      *regexp.Regexp
	labelKeyMax   int
	labelValueMax int
	// maxFileLabels is the limit of the labels of the check-in, less the
	// reported labels that every tool adds.
	maxFileLabels int
	tenantMax     int
}

var loadAPIRules = sync.OnceValues(func() (apiRules, error) {
	label := (&controltowerv1.Label{}).ProtoReflect().Descriptor()
	key := stringRules(label, "key")
	value := stringRules(label, "value")
	checkIn := fieldRules((&ctv1.CheckInRequest{}).ProtoReflect().Descriptor(), "labels").GetRepeated()
	tenant := stringRules((&specv1.ResolvedPolicyHeader{}).ProtoReflect().Descriptor(), "tenant")
	if key.GetPattern() == "" || key.GetMaxLen() == 0 || value.GetMaxLen() == 0 ||
		checkIn.GetMaxItems() == 0 || tenant.GetMaxLen() == 0 {
		return apiRules{}, fmt.Errorf("the label and tenant rules of the API are missing")
	}
	re, err := regexp.Compile(key.GetPattern())
	if err != nil {
		return apiRules{}, fmt.Errorf("the label key rule of the API does not compile: %w", err)
	}
	return apiRules{
		labelKey:      re,
		labelKeyMax:   int(key.GetMaxLen()),
		labelValueMax: int(value.GetMaxLen()),
		maxFileLabels: int(checkIn.GetMaxItems()) - len(endpointsync.ReportedLabels()),
		tenantMax:     int(tenant.GetMaxLen()),
	}, nil
})

func fieldRules(msg protoreflect.MessageDescriptor, field protoreflect.Name) *validate.FieldRules {
	fd := msg.Fields().ByName(field)
	if fd == nil {
		return nil
	}
	rules, _ := proto.GetExtension(fd.Options(), validate.E_Field).(*validate.FieldRules)
	return rules
}

func stringRules(msg protoreflect.MessageDescriptor, field protoreflect.Name) *validate.StringRules {
	return fieldRules(msg, field).GetString()
}

// checkLabel checks one label of the file with the rules of the API for the
// label that the daemon sends.
func (r apiRules) checkLabel(name, value string) string {
	key := managedLabelPrefix + name
	if !r.labelKey.MatchString(key) || utf8.RuneCountInString(key) > r.labelKeyMax {
		return "has a label name that the API refuses. A name has at most 75 letters, digits and the characters _ . $ # -"
	}
	if utf8.RuneCountInString(value) > r.labelValueMax {
		return fmt.Sprintf("has a value that is longer than %d characters", r.labelValueMax)
	}
	return ""
}

// tenantLabel is one label of a tenant domain.
var tenantLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// checkTenant checks a tenant domain: <team>.<organization>.<host>, in lower
// case, as a DNS name. The server splits a tenant domain at the first two
// dots, so a domain with fewer than three labels names no tenant.
func (r apiRules) checkTenant(s string) string {
	parts := strings.Split(s, ".")
	if len(s) > r.tenantMax || len(parts) < 3 {
		return "is not a tenant domain, such as team.org.safedep.io"
	}
	for _, p := range parts {
		if !tenantLabel.MatchString(p) {
			return "is not a tenant domain, such as team.org.safedep.io"
		}
	}
	return ""
}

// useCaseID and toolName are the patterns of the map keys of use_cases and
// tools. A new id or tool validates with the generic shape, so the major
// stays 1.
var (
	useCaseID = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)
	toolName  = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
)

// unknownKeyName matches a key that the reader can report as unknown. Every
// key of a later version of the file is a plain name, so a key with other
// characters is not valid.
var unknownKeyName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)

// contractPath matches a path of the policy contract, such as
// package_admission.cooldown.min_age. dry holds no list of the fields, so a
// lock on a path that a tool does not know still locks: the tool drops the
// value from the cloud at that path.
var contractPath = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}(\.[a-z][a-z0-9_]{0,63}){1,7}$`)

// packageRulesPath is the one contract path whose lock can name an effect.
const packageRulesPath = "core.package_rules"

// suiteVersion is a suite of the tool manifest, or stable.
var suiteVersion = regexp.MustCompile(`^([0-9]{2}\.[0-9]{2}\.[1-9][0-9]*|stable)$`)

// windowsPath matches an absolute Windows path with a drive letter.
var windowsPath = regexp.MustCompile(`^[A-Za-z]:\\`)

// checkAbsolutePath accepts an absolute path of Linux, macOS or Windows. The
// deploy kit writes a file for another OS, so the check does not depend on the
// OS that runs it.
func checkAbsolutePath(s string) string {
	if !strings.HasPrefix(s, "/") && !windowsPath.MatchString(s) {
		return "must be an absolute path"
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		return "must not hold a control character"
	}
	return ""
}

// checkURL accepts an absolute URL with one of schemes and a host, with no
// user and no password. A URL with a password would put a secret into a
// file that every account reads.
func checkURL(s string, schemes ...string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "must be an absolute URL"
	}
	ok := false
	for _, sc := range schemes {
		ok = ok || u.Scheme == sc
	}
	if !ok {
		return "must be a URL with the scheme " + strings.Join(schemes, " or ")
	}
	if u.User != nil {
		return "must not hold a user or a password"
	}
	return ""
}

// checkText accepts display text of at most max characters with no control
// character.
func checkText(s string, maxLen int) string {
	if utf8.RuneCountInString(s) > maxLen {
		return fmt.Sprintf("must be at most %d characters", maxLen)
	}
	if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return "must not hold a control character"
	}
	return ""
}
