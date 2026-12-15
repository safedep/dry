package managed

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The label prefix of the shared managed file. The daemon adds it to each
// label of the file, so a person writes only the name.
const managedLabelPrefix = "managed/"

// The rules of the SafeDep API for a label and a tenant, so that a tool never
// sends a value that the API refuses. vet reads the file with this package
// and must not import the API contract, so the rules are a copy. A test
// compares them with the buf.validate options of the API messages.
const (
	labelKeyMax   = 128
	labelValueMax = 256
	// maxFileLabels is the limit of the labels of the check-in, 32, less
	// the reported labels that every tool adds: reported/os and
	// reported/arch.
	maxFileLabels = 30
	tenantMax     = 253
)

var labelKey = regexp.MustCompile(`^[a-z0-9.-]+/[A-Za-z0-9_.$#-]{1,75}$`)

// checkLabel checks one label of the file with the rules of the API for the
// label that the daemon sends.
func checkLabel(name, value string) string {
	key := managedLabelPrefix + name
	if !labelKey.MatchString(key) || utf8.RuneCountInString(key) > labelKeyMax {
		return "has a label name that the API refuses. A name has at most 75 letters, digits and the characters _ . $ # -"
	}
	if utf8.RuneCountInString(value) > labelValueMax {
		return fmt.Sprintf("has a value that is longer than %d characters", labelValueMax)
	}
	return ""
}

// checkTenant checks a tenant domain: <team>.<organization>.<host>. The
// server splits a tenant domain at the first two dots and looks up the two
// slugs, so a domain needs three parts that are not empty. A slug can hold
// "_" and has no length limit of a DNS label, so the check does not apply the
// rules of a host name.
func checkTenant(s string) string {
	parts := strings.Split(s, ".")
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > tenantMax || len(parts) < 3 {
		return "is not a tenant domain, such as team.org.safedep.io"
	}
	for _, p := range parts {
		if p == "" || strings.ContainsFunc(p, invisible) {
			return "is not a tenant domain, such as team.org.safedep.io"
		}
	}
	return ""
}

// invisible reports a white space, a control or a format character.
func invisible(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

// useCaseID and toolName are the patterns of the map keys of use_cases and
// tools. A new id or tool validates with the generic shape, so the major
// stays 1.
var (
	useCaseID = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)
	toolName  = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
)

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
