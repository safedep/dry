package pb

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	threatintelv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/threatintel/v1"
)

// indicatorPathMaxLen is PATH_MAX on Linux. No real path is longer.
const indicatorPathMaxLen = 4096

var (
	// A domain needs a dot and an alphabetic last label. So a file name with an
	// underscore, a bare host name and an IP address are not domains.
	indicatorDomainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,}$`)

	indicatorMD5Pattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	indicatorSHA1Pattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	indicatorSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	indicatorSHA512Pattern = regexp.MustCompile(`^[0-9a-f]{128}$`)

	indicatorSRIPattern     = regexp.MustCompile(`^(sha256|sha384|sha512)-[A-Za-z0-9+/]+={0,2}$`)
	indicatorPipHashPattern = regexp.MustCompile(`^(sha256|sha384|sha512):[0-9a-f]+$`)

	indicatorIPFSCIDv0Pattern = regexp.MustCompile(`^Qm[1-9A-HJ-NP-Za-km-z]{44}$`)
	indicatorIPFSCIDv1Pattern = regexp.MustCompile(`^b[a-z2-7]{20,}$`)

	indicatorBitcoinPattern  = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{25,62}$`)
	indicatorSegwitPattern   = regexp.MustCompile(`^bc1[02-9ac-hj-np-z]{11,87}$`)
	indicatorEthereumPattern = regexp.MustCompile(`^0x[0-9a-f]{40}$`)
	indicatorCAIP10Pattern   = regexp.MustCompile(`^[a-z0-9]{3,8}:[a-zA-Z0-9-]{1,32}:[a-zA-Z0-9._-]{1,128}$`)
	indicatorHexTxPattern    = regexp.MustCompile(`^(0x)?[0-9a-f]{64}$`)
	indicatorBase58TxPattern = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{43,88}$`)
	indicatorCanisterPattern = regexp.MustCompile(`^([a-z0-9]{5}-)+[a-z0-9]{3}$`)

	indicatorRegistryHandlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
	indicatorRepositoryPattern     = regexp.MustCompile(`^[a-z0-9.-]+/[a-z0-9._-]+/[a-z0-9._-]+$`)
	indicatorCommitPattern         = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	indicatorFingerprintPattern    = regexp.MustCompile(`^[0-9a-f]{32,64}$`)

	// A public report often truncates the secret of a token, so the pattern does
	// not check its length.
	indicatorTelegramTokenPattern = regexp.MustCompile(`^[0-9]{5,}:[A-Za-z0-9_-]*$`)
	// The id of a group or a channel is negative.
	indicatorTelegramChatPattern = regexp.MustCompile(`^-?[0-9]{1,19}$`)
)

// indicatorValueRules holds the rule of each indicator type. A rule takes a
// trimmed value that is not empty.
var indicatorValueRules = map[threatintelv1.IndicatorType]func(string) (string, error){
	threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN:        canonicalIndicatorDomain,
	threatintelv1.IndicatorType_INDICATOR_TYPE_DNS_EXFIL_DOMAIN: canonicalIndicatorDomain,
	threatintelv1.IndicatorType_INDICATOR_TYPE_DGA_DOMAIN:       canonicalIndicatorDomain,

	threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL:      canonicalIndicatorURL,
	threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_URL: canonicalIndicatorURL,
	threatintelv1.IndicatorType_INDICATOR_TYPE_EXFIL_URL:   canonicalIndicatorURL,
	threatintelv1.IndicatorType_INDICATOR_TYPE_WEBHOOK:     canonicalIndicatorURL,

	threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV4:     canonicalIndicatorIPv4,
	threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV6:     canonicalIndicatorIPv6,
	threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT: canonicalIndicatorEndpoint,

	threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA256:       lowercaseIndicator(indicatorSHA256Pattern, "want 64 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_SHA256:    lowercaseIndicator(indicatorSHA256Pattern, "want 64 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_BINARY_SHA256:     lowercaseIndicator(indicatorSHA256Pattern, "want 64 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA512:       lowercaseIndicator(indicatorSHA512Pattern, "want 128 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA1:         lowercaseIndicator(indicatorSHA1Pattern, "want 40 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_MD5:          lowercaseIndicator(indicatorMD5Pattern, "want 32 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_PACKAGE_INTEGRITY: canonicalIndicatorIntegrity,
	threatintelv1.IndicatorType_INDICATOR_TYPE_IPFS_CID:          canonicalIndicatorIPFSCID,

	threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS:           canonicalIndicatorBitcoin,
	threatintelv1.IndicatorType_INDICATOR_TYPE_ETH_ADDRESS:           lowercaseIndicator(indicatorEthereumPattern, "want 0x and 40 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_CRYPTO_WALLET_ADDRESS: canonicalIndicatorWallet,
	threatintelv1.IndicatorType_INDICATOR_TYPE_BLOCKCHAIN_TX_HASH:    canonicalIndicatorTxHash,
	threatintelv1.IndicatorType_INDICATOR_TYPE_ICP_CANISTER_ID:       lowercaseIndicator(indicatorCanisterPattern, "want groups of 5 characters and a last group of 3"),

	threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_EMAIL:  canonicalIndicatorEmail,
	threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_HANDLE: lowercaseIndicator(indicatorRegistryHandlePattern, "want a registry handle"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_NPM_USER:          lowercaseIndicator(indicatorRegistryHandlePattern, "want a registry handle"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_PYPI_USER:         lowercaseIndicator(indicatorRegistryHandlePattern, "want a registry handle"),

	threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY:      canonicalIndicatorRepository,
	threatintelv1.IndicatorType_INDICATOR_TYPE_VCS_COMMIT:             lowercaseIndicator(indicatorCommitPattern, "want 7 to 64 hex characters"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_CONTAINER_IMAGE:        canonicalIndicatorContainerImage,
	threatintelv1.IndicatorType_INDICATOR_TYPE_PUBLIC_KEY_FINGERPRINT: canonicalIndicatorFingerprint,

	threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_BOT_TOKEN: verbatimIndicator(indicatorTelegramTokenPattern, "want <bot id>:<secret>"),
	threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_CHAT_ID:   verbatimIndicator(indicatorTelegramChatPattern, "want 1 to 19 digits"),

	threatintelv1.IndicatorType_INDICATOR_TYPE_UPLOAD_TOOL:         canonicalIndicatorLabel,
	threatintelv1.IndicatorType_INDICATOR_TYPE_REGISTRAR_SIGNATURE: canonicalIndicatorLabel,

	threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_NAME: canonicalIndicatorFileName,
	threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_PATH: canonicalIndicatorFilePath,

	// Case and inner whitespace are part of these values: keys, tokens, command
	// lines, paths and headers. ssh -N is not ssh -n.
	threatintelv1.IndicatorType_INDICATOR_TYPE_EMBEDDED_CREDENTIAL:  keepIndicator,
	threatintelv1.IndicatorType_INDICATOR_TYPE_PERSISTENCE_ARTIFACT: keepIndicator,
	threatintelv1.IndicatorType_INDICATOR_TYPE_OBFUSCATION_MARKER:   keepIndicator,
	threatintelv1.IndicatorType_INDICATOR_TYPE_HTTP_HEADER:          keepIndicator,
}

// CanonicalIndicatorValue returns the value of an indicator in the one form that
// its type is stored and compared in. Evil.Example.com. and evil.example.com
// give one value, so a store can match on the pair of type and value. It returns
// an error when the value does not have the shape of its type, and when the type
// has no rule.
//
// The output is frozen. malysis stores it as the identity of an indicator, and
// control-tower matches a lookup against the stored value. A changed rule splits
// one stored indicator into two, and a lookup misses the old one. Change a rule
// only together with a migration of the stored values.
//
// The function does not restore a defanged value, such as evil[.]example. A
// caller that takes values from people does that first.
//
// The error does not contain the value. The value can be a credential, or what a
// customer looked up, and a caller may log the error.
func CanonicalIndicatorValue(indicatorType threatintelv1.IndicatorType, value string) (string, error) {
	rule, ok := indicatorValueRules[indicatorType]
	if !ok {
		return "", fmt.Errorf("no canonical form for indicator type %s", indicatorType)
	}

	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("invalid %s: empty value", indicatorType)
	}

	canonical, err := rule(value)
	if err != nil {
		return "", fmt.Errorf("invalid %s: %w", indicatorType, err)
	}
	return canonical, nil
}

func keepIndicator(v string) (string, error) { return v, nil }

func verbatimIndicator(pattern *regexp.Regexp, want string) func(string) (string, error) {
	return func(v string) (string, error) {
		if !pattern.MatchString(v) {
			return "", errors.New(want)
		}
		return v, nil
	}
}

func lowercaseIndicator(pattern *regexp.Regexp, want string) func(string) (string, error) {
	match := verbatimIndicator(pattern, want)
	return func(v string) (string, error) { return match(lowercase(v)) }
}

// lowercase is strings.ToLower, except for the dotted capital I (U+0130). ToLower
// maps it to a plain i, so ex\u0130mple.com would become the name of another domain.
// IDNA maps it to an i and a combining dot, as here.
func lowercase(v string) string {
	return strings.ToLower(strings.ReplaceAll(v, "\u0130", "i\u0307"))
}

func canonicalIndicatorDomain(v string) (string, error) {
	v = lowercase(strings.TrimSuffix(v, "."))
	if !indicatorDomainPattern.MatchString(v) {
		return "", errors.New("want dot-separated labels and an alphabetic top-level domain")
	}
	return v, nil
}

func canonicalIndicatorURL(v string) (string, error) {
	u, err := url.Parse(v)
	if err != nil {
		// The text of err holds the URL.
		return "", errors.New("not a URL")
	}
	if u.Scheme == "" || u.Hostname() == "" {
		return "", errors.New("missing scheme or host")
	}

	switch u.Scheme {
	case "ipfs", "ipns", "ar":
		// The host is a content ID, which can be case-sensitive.
		return u.String(), nil
	}

	host, port := canonicalIndicatorHost(u.Hostname()), u.Port()
	if host == "" {
		return "", errors.New("missing scheme or host")
	}
	// url.Parse takes a second port as part of the host, except for http and https.
	if strings.Contains(host, ":") && !strings.HasPrefix(u.Host, "[") {
		return "", errors.New("not a URL")
	}
	if port != "" {
		if port, err = canonicalIndicatorPort(port); err != nil {
			return "", err
		}
	}
	if u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443" {
		port = ""
	}

	switch {
	case port != "":
		u.Host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		u.Host = "[" + host + "]"
	default:
		u.Host = host
	}
	return u.String(), nil
}

// canonicalIndicatorHost gives one spelling to a host of a URL or an endpoint. An
// IPv6 address has many, and a final dot does not change a domain name.
func canonicalIndicatorHost(host string) string {
	host = strings.TrimRight(host, ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return lowercase(host)
}

func canonicalIndicatorPort(port string) (string, error) {
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", errors.New("port is not between 1 and 65535")
	}
	return strconv.Itoa(number), nil
}

func canonicalIndicatorIPv4(v string) (string, error) {
	ip := net.ParseIP(v).To4()
	if ip == nil {
		return "", errors.New("not an IPv4 address")
	}
	return ip.String(), nil
}

func canonicalIndicatorIPv6(v string) (string, error) {
	ip := net.ParseIP(v)
	if ip == nil || ip.To4() != nil {
		return "", errors.New("not an IPv6 address")
	}
	return ip.String(), nil
}

func canonicalIndicatorEndpoint(v string) (string, error) {
	host, port, err := net.SplitHostPort(v)
	if err != nil {
		return "", errors.New("want host:port")
	}
	if host = canonicalIndicatorHost(host); host == "" {
		return "", errors.New("want host:port")
	}
	if port, err = canonicalIndicatorPort(port); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, port), nil
}

// canonicalIndicatorIntegrity lowercases the algorithm of a Subresource Integrity
// digest and keeps its base64 part, where case matters.
func canonicalIndicatorIntegrity(v string) (string, error) {
	if algorithm, digest, ok := strings.Cut(v, "-"); ok {
		v = strings.ToLower(algorithm) + "-" + digest
		if indicatorSRIPattern.MatchString(v) {
			return v, nil
		}
	} else if v = strings.ToLower(v); indicatorPipHashPattern.MatchString(v) {
		return v, nil
	}
	return "", errors.New("want <algorithm>-<base64> or <algorithm>:<hex>")
}

// canonicalIndicatorIPFSCID keeps a CIDv0, because base58 is case-sensitive, and
// lowercases a CIDv1.
func canonicalIndicatorIPFSCID(v string) (string, error) {
	if indicatorIPFSCIDv0Pattern.MatchString(v) {
		return v, nil
	}
	if v = strings.ToLower(v); indicatorIPFSCIDv1Pattern.MatchString(v) {
		return v, nil
	}
	return "", errors.New("not an IPFS CID")
}

// canonicalIndicatorBitcoin keeps a base58 address, which is case-sensitive, and
// lowercases a SegWit address (bc1). BIP 173 refuses a SegWit address in mixed case,
// and no base58 address starts with bc1.
func canonicalIndicatorBitcoin(v string) (string, error) {
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "bc1") {
		if v != lower && v != strings.ToUpper(v) || !indicatorSegwitPattern.MatchString(lower) {
			return "", errors.New("want a bc1 address in one case")
		}
		return lower, nil
	}
	if !indicatorBitcoinPattern.MatchString(v) {
		return "", errors.New("want a base58 or a bc1 address")
	}
	return v, nil
}

// canonicalIndicatorWallet takes a CAIP-10 account id, so one address on two
// chains gives two values. It keeps the case of the reference and the address,
// which matters on most chains.
func canonicalIndicatorWallet(v string) (string, error) {
	namespace, account, _ := strings.Cut(v, ":")
	v = strings.ToLower(namespace) + ":" + account
	if !indicatorCAIP10Pattern.MatchString(v) {
		return "", errors.New("want CAIP-10 <namespace>:<reference>:<address>")
	}
	return v, nil
}

// canonicalIndicatorTxHash lowercases a hex hash and keeps a base58 hash, which
// is case-sensitive.
func canonicalIndicatorTxHash(v string) (string, error) {
	if lower := strings.ToLower(v); indicatorHexTxPattern.MatchString(lower) {
		return lower, nil
	}
	if indicatorBase58TxPattern.MatchString(v) {
		return v, nil
	}
	return "", errors.New("want a hex or a base58 transaction hash")
}

func canonicalIndicatorEmail(v string) (string, error) {
	v = lowercase(v)
	if !strings.Contains(v, "@") || strings.HasPrefix(v, "@") || strings.HasSuffix(v, "@") {
		return "", errors.New("not an email address")
	}
	return v, nil
}

func canonicalIndicatorRepository(v string) (string, error) {
	_, rest, isURL := strings.Cut(v, "://")
	if isURL {
		v = rest
	}
	if login, rest, ok := strings.Cut(v, "@"); ok && !strings.ContainsAny(login, "/?#") {
		v = rest
		if !isURL {
			// Git also writes ssh://git@host/owner/name as git@host:owner/name.
			v = strings.Replace(v, ":", "/", 1)
		}
	}
	v = strings.TrimSuffix(lowercase(v), "/")
	for strings.HasSuffix(v, ".git") {
		v = strings.TrimSuffix(v, ".git")
	}
	if !indicatorRepositoryPattern.MatchString(v) {
		return "", errors.New("want host/owner/name")
	}
	return v, nil
}

func canonicalIndicatorContainerImage(v string) (string, error) {
	image, err := CanonicalContainerImage(v)
	if err != nil {
		// The text of err holds the reference.
		return "", errors.New("not a container image reference")
	}
	return image, nil
}

var indicatorFingerprintSeparators = strings.NewReplacer(" ", "", ":", "")

func canonicalIndicatorFingerprint(v string) (string, error) {
	v = strings.ToLower(indicatorFingerprintSeparators.Replace(v))
	if !indicatorFingerprintPattern.MatchString(v) {
		return "", errors.New("want 32 to 64 hex characters")
	}
	return v, nil
}

func canonicalIndicatorLabel(v string) (string, error) {
	return strings.ToLower(strings.Join(strings.Fields(v), " ")), nil
}

func canonicalIndicatorFileName(v string) (string, error) {
	if strings.ContainsAny(v, `/\`) {
		return "", errors.New("a file name has no path separator")
	}
	return canonicalIndicatorFilePath(v)
}

func canonicalIndicatorFilePath(v string) (string, error) {
	if strings.ContainsRune(v, 0) {
		return "", errors.New("contains a null byte")
	}
	if len(v) > indicatorPathMaxLen {
		return "", fmt.Errorf("longer than %d bytes", indicatorPathMaxLen)
	}
	return v, nil
}
