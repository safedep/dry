package endpointidentity

import (
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateEndpointID(t *testing.T) {
	cases := []struct {
		id    string
		valid bool
	}{
		{"runner-7", true},
		{"gh:safedep/pmg", true},
		{"k8s:prod-eu/payments/checkout", true},
		{"ordinateur-de-zo\u00e9", true},
		{strings.Repeat("a", maxEndpointIDLength), true},
		{strings.Repeat("\u00e9", maxEndpointIDLength), true},
		{"", false},
		{strings.Repeat("a", maxEndpointIDLength+1), false},
		{"runner 7", false},
		{"runner-7\n", false},
		{"runner\u00a07", false},
		{"runner\u20287", false},
		{"runner\x7f7", false},
		{"\ufeffrunner-7", false},
		{"runner\u200b7", false},
		{"runner\u00ad7", false},
		{"runner\xff7", false},
	}

	for _, tc := range cases {
		t.Run(strings.ToValidUTF8(tc.id, "?"), func(t *testing.T) {
			err := ValidateEndpointID(tc.id)
			if tc.valid {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrInvalidEndpointID)
		})
	}
}

// FuzzValidateEndpointID checks that an id that passes is one that SafeDep
// Cloud accepts and that names one endpoint: valid UTF-8, 1 to 200
// characters, and no character that a script or a terminal can hide.
func FuzzValidateEndpointID(f *testing.F) {
	for _, seed := range []string{
		"runner-7", "gh:safedep/pmg", "", " ", "a b", "a\n", "\x00", "\xff", "\u00e9", "\u2028", "\ufeffa", "a\u200bb",
		strings.Repeat("a", maxEndpointIDLength+1),
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, id string) {
		if ValidateEndpointID(id) != nil {
			return
		}
		require.True(t, utf8ValidAndBounded(id), "accepted %q", id)
		for _, r := range id {
			require.False(t, r <= ' ' || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x85 || r == 0xa0 ||
				r == 0x1680 || (r >= 0x2000 && r <= 0x200a) || r == 0x2028 || r == 0x2029 ||
				r == 0x202f || r == 0x205f || r == 0x3000 ||
				r == 0xfeff || (r >= 0x200b && r <= 0x200f) || r == 0x00ad || unicode.In(r, unicode.Cf),
				"accepted %q with %U", id, r)
		}
	})
}

func utf8ValidAndBounded(id string) bool {
	if id == "" || strings.ToValidUTF8(id, "\x00") != id {
		return false
	}
	return len([]rune(id)) <= maxEndpointIDLength
}
