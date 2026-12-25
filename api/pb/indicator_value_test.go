package pb

import (
	"strings"
	"testing"

	threatintelv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/threatintel/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// malysis stores these values as the identity of an indicator, and control-tower
// matches a lookup against them. A test that fails here means stored indicators
// no longer match. Do not edit a want to make it pass.
func TestCanonicalIndicatorValueIsFrozen(t *testing.T) {
	hex := func(n int) string { return strings.Repeat("ab", n/2) }

	cases := []struct {
		name string
		typ  threatintelv1.IndicatorType
		in   string
		want string
	}{
		{"domain case, trailing dot and space", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN, "  Evil.Example.COM. ", "evil.example.com"},
		{"domain with hyphen", threatintelv1.IndicatorType_INDICATOR_TYPE_DNS_EXFIL_DOMAIN, "evil-host.example.com", "evil-host.example.com"},
		{"dga domain", threatintelv1.IndicatorType_INDICATOR_TYPE_DGA_DOMAIN, "Xj3k9zQ.com", "xj3k9zq.com"},

		{"url scheme and host lowercased, path kept", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "HTTPS://Evil.Example.COM/Path?X=1", "https://evil.example.com/Path?X=1"},
		{"url default http port dropped", threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_URL, "http://evil.com:80/stage2", "http://evil.com/stage2"},
		{"url default https port dropped", threatintelv1.IndicatorType_INDICATOR_TYPE_EXFIL_URL, "https://evil.com:443/c", "https://evil.com/c"},
		{"url port of the other scheme kept", threatintelv1.IndicatorType_INDICATOR_TYPE_EXFIL_URL, "http://evil.com:443/c", "http://evil.com:443/c"},
		{"url other port kept", threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_URL, "http://evil.com:27418/a", "http://evil.com:27418/a"},
		{"webhook", threatintelv1.IndicatorType_INDICATOR_TYPE_WEBHOOK, "https://Discord.com/api/webhooks/1/aBc", "https://discord.com/api/webhooks/1/aBc"},
		{"url ipv6 host", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://[2001:0DB8:0:0:0:0:0:1]:80/a", "http://[2001:db8::1]/a"},
		{"url ipv6 host with port", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://[2001:0DB8:0:0:0:0:0:1]:8080/a", "http://[2001:db8::1]:8080/a"},
		{"url final dot and port zeros", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://evil.example.com.:0080/a", "http://evil.example.com/a"},
		{"url https port on http kept", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://evil.example.com:443/a", "http://evil.example.com:443/a"},
		{"url http port on https kept", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "https://evil.example.com:80/a", "https://evil.example.com:80/a"},
		{"ipfs url keeps the content id", threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_URL, "IPFS://QmYwAPJzv5CZsnA625s3Xf2nemtYgPpHdWEz79ojWnPbdG/a.js", "ipfs://QmYwAPJzv5CZsnA625s3Xf2nemtYgPpHdWEz79ojWnPbdG/a.js"},
		{"ipns url keeps the key", threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_URL, "ipns://QmYwAPJzv5CZsnA625s3Xf2nemtYgPpHdWEz79ojWnPbdG/a.js", "ipns://QmYwAPJzv5CZsnA625s3Xf2nemtYgPpHdWEz79ojWnPbdG/a.js"},
		{"arweave url keeps the transaction id", threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_URL, "ar://bNbA3TEQVL60xlgCcqdz4ZPHFZ711cZ3hmkpGttDt_U", "ar://bNbA3TEQVL60xlgCcqdz4ZPHFZ711cZ3hmkpGttDt_U"},
		{"url dotted capital I is not i", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://ex\u0130mple.com/a", "http://exi%CC%87mple.com/a"},

		{"ipv4", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV4, "1.2.3.4", "1.2.3.4"},
		{"ipv4-mapped ipv6", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV4, "::ffff:1.2.3.4", "1.2.3.4"},
		{"ipv6 shortened", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV6, "2001:0DB8::0001", "2001:db8::1"},
		{"endpoint", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "Evil.Example.com:8080", "evil.example.com:8080"},
		{"endpoint ipv6", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "[2001:DB8::1]:443", "[2001:db8::1]:443"},

		{"endpoint ipv6 expanded", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "[2001:0db8:0:0:0:0:0:1]:443", "[2001:db8::1]:443"},
		{"endpoint ipv6 expanded with a final dot", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "[2001:0db8:0:0:0:0:0:1.]:443", "[2001:db8::1]:443"},
		{"endpoint final dots", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "evil.example.com..:443", "evil.example.com:443"},
		{"endpoint port without sign or zeros", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "evil.example.com:+0443", "evil.example.com:443"},
		{"endpoint dotted capital I is not i", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "ex\u0130mple.com:443", "exi\u0307mple.com:443"},

		{"file sha256", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA256, strings.ToUpper(hex(64)), hex(64)},
		{"payload sha256", threatintelv1.IndicatorType_INDICATOR_TYPE_PAYLOAD_SHA256, strings.ToUpper(hex(64)), hex(64)},
		{"binary sha256", threatintelv1.IndicatorType_INDICATOR_TYPE_BINARY_SHA256, strings.ToUpper(hex(64)), hex(64)},
		{"sha512", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA512, strings.ToUpper(hex(128)), hex(128)},
		{"sha1", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA1, strings.ToUpper(hex(40)), hex(40)},
		{"md5", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_MD5, strings.ToUpper(hex(32)), hex(32)},
		{"sri algorithm lowercased, digest kept", threatintelv1.IndicatorType_INDICATOR_TYPE_PACKAGE_INTEGRITY, "SHA512-oQ0bZ9k+/A==", "sha512-oQ0bZ9k+/A=="},
		{"pip hash", threatintelv1.IndicatorType_INDICATOR_TYPE_PACKAGE_INTEGRITY, "SHA256:ABCDEF012345", "sha256:abcdef012345"},
		{"cidv0 kept", threatintelv1.IndicatorType_INDICATOR_TYPE_IPFS_CID, "QmYwAPJzv5CZsnA625s3Xf2nemtYgPpHdWEz79ojWnPbdG", "QmYwAPJzv5CZsnA625s3Xf2nemtYgPpHdWEz79ojWnPbdG"},
		{"cidv1 lowercased", threatintelv1.IndicatorType_INDICATOR_TYPE_IPFS_CID, "BAFYBEIGDYRZT5SFP7UDM7HU76UH7Y26NF3EFUYLQABF3OCLGTQY55FBZDI", "bafybeigdyrzt5sfp7udm7hu76uh7y26nf3efuylqabf3oclgtqy55fbzdi"},

		{"btc address kept", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "1BoatSLRHtKNngkdXEeobR76b53LETtpyT", "1BoatSLRHtKNngkdXEeobR76b53LETtpyT"},
		{"segwit btc address", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "BC1QW508D6QEJXTDG4Y5R3ZARVARY0C5XW7KV8F3T4", "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"},
		{"taproot btc address", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "bc1p5cyxnuxmeuwuvkwfem96lqzszd02n6xdcjrs20cac6yqjjwudpxqkedrcr", "bc1p5cyxnuxmeuwuvkwfem96lqzszd02n6xdcjrs20cac6yqjjwudpxqkedrcr"},
		{"eth address", threatintelv1.IndicatorType_INDICATOR_TYPE_ETH_ADDRESS, "0x" + strings.ToUpper(hex(40)), "0x" + hex(40)},
		{"wallet namespace lowercased, address kept", threatintelv1.IndicatorType_INDICATOR_TYPE_CRYPTO_WALLET_ADDRESS, "Solana:5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp:9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM", "solana:5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp:9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"},
		{"hex transaction hash", threatintelv1.IndicatorType_INDICATOR_TYPE_BLOCKCHAIN_TX_HASH, "0X" + strings.ToUpper(hex(64)), "0x" + hex(64)},
		{"base58 transaction hash kept", threatintelv1.IndicatorType_INDICATOR_TYPE_BLOCKCHAIN_TX_HASH, "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp9WzDXwBbmkg8ZTbNMqUxvQRAyrZ", "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdp9WzDXwBbmkg8ZTbNMqUxvQRAyrZ"},
		{"canister id", threatintelv1.IndicatorType_INDICATOR_TYPE_ICP_CANISTER_ID, "RYJL3-TYAAA-AAAAA-AAABA-CAI", "ryjl3-tyaaa-aaaaa-aaaba-cai"},

		{"email keeps its tag", threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_EMAIL, "Alice+Tag@Example.COM", "alice+tag@example.com"},
		{"email dotted capital I is not i", threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_EMAIL, "al\u0130ce@example.com", "ali\u0307ce@example.com"},
		{"maintainer handle", threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_HANDLE, "DominicTarr", "dominictarr"},
		{"npm user", threatintelv1.IndicatorType_INDICATOR_TYPE_NPM_USER, "Foo.bar_baz-qux", "foo.bar_baz-qux"},
		{"pypi user", threatintelv1.IndicatorType_INDICATOR_TYPE_PYPI_USER, "Foo", "foo"},

		{"repository from clone url", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "https://github.com/Foo/Bar.git/", "github.com/foo/bar"},
		{"repository suffix in capitals", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "github.com/Foo/Bar.GIT", "github.com/foo/bar"},
		{"repository suffix twice", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "github.com/foo/bar.git.git", "github.com/foo/bar"},
		{"repository from ssh url", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "ssh://git@github.com/Foo/Bar.git", "github.com/foo/bar"},
		{"repository from the scp form of git", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "git@github.com:Foo/Bar.git", "github.com/foo/bar"},
		{"repository without the token of its url", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "https://user:token@github.com/foo/bar", "github.com/foo/bar"},
		{"short commit", threatintelv1.IndicatorType_INDICATOR_TYPE_VCS_COMMIT, "ABCDEF1", "abcdef1"},
		{"container image", threatintelv1.IndicatorType_INDICATOR_TYPE_CONTAINER_IMAGE, "Evil/Miner:Latest", "docker.io/evil/miner:Latest"},
		{"key fingerprint", threatintelv1.IndicatorType_INDICATOR_TYPE_PUBLIC_KEY_FINGERPRINT, "AB:CD EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89", "abcdef0123456789abcdef0123456789"},

		{"bot token", threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_BOT_TOKEN, "7870147428:AAGbYG-x_y", "7870147428:AAGbYG-x_y"},
		{"bot token without its secret", threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_BOT_TOKEN, "7870147428:", "7870147428:"},
		{"group chat id", threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_CHAT_ID, "-1001234567890", "-1001234567890"},

		{"upload tool", threatintelv1.IndicatorType_INDICATOR_TYPE_UPLOAD_TOOL, "  Twine   4.0.2 ", "twine 4.0.2"},
		{"registrar signature", threatintelv1.IndicatorType_INDICATOR_TYPE_REGISTRAR_SIGNATURE, "NPM-CLI  v8", "npm-cli v8"},

		{"file name", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_NAME, "Update.exe", "Update.exe"},
		{"windows path", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_PATH, `%APPDATA%\Microsoft\Evil.exe`, `%APPDATA%\Microsoft\Evil.exe`},
		{"longest path", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_PATH, "/" + strings.Repeat("a", 4095), "/" + strings.Repeat("a", 4095)},
		{"persistence command", threatintelv1.IndicatorType_INDICATOR_TYPE_PERSISTENCE_ARTIFACT, " ssh -N  -R '*:0:localhost:22' ", "ssh -N  -R '*:0:localhost:22'"},
		{"credential", threatintelv1.IndicatorType_INDICATOR_TYPE_EMBEDDED_CREDENTIAL, "  API_key   =   Xyz\n", "API_key   =   Xyz"},
		{"obfuscation marker", threatintelv1.IndicatorType_INDICATOR_TYPE_OBFUSCATION_MARKER, "\t_0x4F2a   array\n", "_0x4F2a   array"},
		{"header", threatintelv1.IndicatorType_INDICATOR_TYPE_HTTP_HEADER, "  X-Token:XWiA8g ", "X-Token:XWiA8g"},
	}

	covered := map[threatintelv1.IndicatorType]bool{}
	for _, tc := range cases {
		covered[tc.typ] = true
		t.Run(tc.name, func(t *testing.T) {
			got, err := CanonicalIndicatorValue(tc.typ, tc.in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			// A client sends back a value that it read from the feed.
			again, err := CanonicalIndicatorValue(tc.typ, got)
			require.NoError(t, err)
			assert.Equal(t, got, again)
		})
	}

	// A type that the API adds needs a rule and a case here. Without a rule, every
	// indicator of the type is refused.
	for number, name := range threatintelv1.IndicatorType_name {
		typ := threatintelv1.IndicatorType(number)
		if typ != threatintelv1.IndicatorType_INDICATOR_TYPE_UNSPECIFIED {
			assert.True(t, covered[typ], "%s has no case", name)
		}
	}
}

func TestCanonicalIndicatorValueRefusesAValueOfAnotherShape(t *testing.T) {
	hex := func(n int) string { return strings.Repeat("ab", n/2) }

	cases := []struct {
		name string
		typ  threatintelv1.IndicatorType
		in   string
	}{
		{"single label domain", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN, "localhost"},
		{"ip address as domain", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN, "10.20.30.40"},
		{"file name as domain", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN, "tld_match_in_unified-schema.json"},
		{"defanged domain", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN, "evil[.]example.com"},
		{"label starts with hyphen", threatintelv1.IndicatorType_INDICATOR_TYPE_DGA_DOMAIN, "-bad.example.com"},
		{"dotted capital I in domain", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_DOMAIN, "ex\u0130mple.com"},
		{"url without scheme", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "evil.example.com/path"},
		{"url without host", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "mailto:evil"},
		{"url with a port and no host", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://:80"},
		{"url with two ports", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "tcp://evil.example.com:80:80/a"},
		{"url with a dot as host", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://./a"},
		{"url port out of range", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_URL, "http://evil.example.com:65536/a"},
		{"url with bad escape", threatintelv1.IndicatorType_INDICATOR_TYPE_WEBHOOK, "https://evil.example.com/%zz"},
		{"ipv6 as ipv4", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV4, "2001:db8::1"},
		{"ipv4 as ipv6", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV6, "10.20.30.40"},
		{"text as ipv6", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_IPV6, "evil.example.com"},
		{"endpoint without port", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "evil.example.com"},
		{"endpoint without host", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, ":8080"},
		{"endpoint port zero", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "evil.example.com:0"},
		{"endpoint port too high", threatintelv1.IndicatorType_INDICATOR_TYPE_C2_ENDPOINT, "evil.example.com:65536"},
		{"sha256 too short", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA256, hex(62)},
		{"sha256 too long", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA256, hex(66)},
		{"sha512 of another length", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA512, hex(64)},
		{"sha1 of another length", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_SHA1, hex(64)},
		{"md5 not hex", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_MD5, strings.Repeat("zz", 16)},
		{"integrity without algorithm", threatintelv1.IndicatorType_INDICATOR_TYPE_PACKAGE_INTEGRITY, "deadbeef"},
		{"integrity algorithm unknown", threatintelv1.IndicatorType_INDICATOR_TYPE_PACKAGE_INTEGRITY, "sha1-oQ0bZ9k"},
		{"not a cid", threatintelv1.IndicatorType_INDICATOR_TYPE_IPFS_CID, "not-a-cid"},
		{"btc address with zero", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "0BoatSLRHtKNngkdXEeobR76b53LETtpyT"},
		{"segwit btc address in mixed case, base58 characters only", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "bc1" + strings.Repeat("q", 30) + "Q"},
		{"segwit btc address with a character outside bech32", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "bc1" + strings.Repeat("b", 30)},
		{"segwit btc address in mixed case", threatintelv1.IndicatorType_INDICATOR_TYPE_BTC_ADDRESS, "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3T4"},
		{"eth address without prefix", threatintelv1.IndicatorType_INDICATOR_TYPE_ETH_ADDRESS, hex(40)},
		{"wallet without chain", threatintelv1.IndicatorType_INDICATOR_TYPE_CRYPTO_WALLET_ADDRESS, "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa"},
		{"wallet with a fourth part", threatintelv1.IndicatorType_INDICATOR_TYPE_CRYPTO_WALLET_ADDRESS, "eip155:1:0xab:cd"},
		{"not a transaction hash", threatintelv1.IndicatorType_INDICATOR_TYPE_BLOCKCHAIN_TX_HASH, "not-a-hash"},
		{"not a canister", threatintelv1.IndicatorType_INDICATOR_TYPE_ICP_CANISTER_ID, "notacanister"},
		{"email without local part", threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_EMAIL, "@example.com"},
		{"email without domain", threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_EMAIL, "alice@"},
		{"email without at sign", threatintelv1.IndicatorType_INDICATOR_TYPE_MAINTAINER_EMAIL, "alice.example.com"},
		{"handle starts with dot", threatintelv1.IndicatorType_INDICATOR_TYPE_NPM_USER, ".starts-with-dot"},
		{"repository without owner", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "github.com/foo"},
		{"repository with an at sign in its path", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "github.com/foo@bar.com/baz"},
		{"repository in the query of another host", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "https://example.org?@github.com/foo/bar"},
		{"repository in the fragment of another host", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "https://example.org#@github.com/foo/bar"},
		{"email is no repository", threatintelv1.IndicatorType_INDICATOR_TYPE_SOURCE_REPOSITORY, "git@github.com"},
		{"commit too short", threatintelv1.IndicatorType_INDICATOR_TYPE_VCS_COMMIT, "abcdef"},
		{"container image with empty path part", threatintelv1.IndicatorType_INDICATOR_TYPE_CONTAINER_IMAGE, "evil//img"},
		{"not a fingerprint", threatintelv1.IndicatorType_INDICATOR_TYPE_PUBLIC_KEY_FINGERPRINT, "not-a-key"},
		{"bot token without id", threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_BOT_TOKEN, "AAGbYG-secret"},
		{"chat name", threatintelv1.IndicatorType_INDICATOR_TYPE_TELEGRAM_CHAT_ID, "@evilchannel"},
		{"file name with slash", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_NAME, "dir/Update.exe"},
		{"file name with backslash", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_NAME, `dir\Update.exe`},
		{"file name with null byte", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_NAME, "evil\x00.exe"},
		{"path too long", threatintelv1.IndicatorType_INDICATOR_TYPE_FILE_PATH, "/" + strings.Repeat("a", 4096)},
		{"type with no rule", threatintelv1.IndicatorType_INDICATOR_TYPE_UNSPECIFIED, "evil.example.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CanonicalIndicatorValue(tc.typ, tc.in)
			require.Error(t, err)
			assert.Empty(t, got)
			// control-tower can log the error, and the value is what a customer
			// looked up.
			assert.NotContains(t, err.Error(), tc.in)
		})
	}

	for number, name := range threatintelv1.IndicatorType_name {
		_, err := CanonicalIndicatorValue(threatintelv1.IndicatorType(number), " \t\n")
		assert.Error(t, err, "%s takes an empty value", name)
	}
}
