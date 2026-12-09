package verifier

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// SHA256Hex returns the lowercase hex SHA-256 of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ParseChecksums reads a goreleaser checksums.txt: one line "<sha256 hex>  <file name>" for each file.
// It refuses a malformed line and a file name that appears twice, so one name has one digest.
func ParseChecksums(data []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	line := 0
	for sc.Scan() {
		line++
		text := sc.Text()
		if text == "" {
			continue
		}
		digest, name, ok := strings.Cut(text, "  ")
		if !ok || name == "" || strings.ContainsAny(name, "/\\ \t") {
			return nil, fmt.Errorf("checksums.txt line %d: want \"<sha256>  <file>\"", line)
		}
		if !isSHA256Hex(digest) {
			return nil, fmt.Errorf("checksums.txt line %d: %q is not a SHA-256 hex digest", line, digest)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("checksums.txt line %d: %s appears twice", line, name)
		}
		out[name] = digest
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read checksums.txt: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("checksums.txt names no file")
	}
	return out, nil
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
