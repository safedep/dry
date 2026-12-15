package duration

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A config key or a flag with a day unit must read as the person meant it,
// and a value that the person did not mean must fail, not read as another
// time.
func TestParse(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{in: "30d", want: 30 * 24 * time.Hour},
		{in: "1d12h", want: 36 * time.Hour},
		{in: "7d", want: 168 * time.Hour},
		{in: "07d", want: 168 * time.Hour},
		{in: "48h", want: 48 * time.Hour},
		{in: "90m", want: 90 * time.Minute},
		{in: "1h30m", want: 90 * time.Minute},
		{in: " 2d ", want: 48 * time.Hour},
		{in: "0s", want: 0},
		{in: "-1h", want: -time.Hour},
		{in: "100000d", want: 100000 * 24 * time.Hour},
		{in: "d", wantErr: true},
		{in: "30days", wantErr: true},
		{in: "1d-1h", wantErr: true},
		{in: "1d-0h", wantErr: true},
		{in: "1d+1h", wantErr: true},
		{in: "1d 2h", wantErr: true},
		{in: "1.5d", wantErr: true},
		{in: "-1d", wantErr: true},
		{in: "1w", wantErr: true},
		{in: "200000d", wantErr: true},
		{in: "99999999999999999999d", wantErr: true},
		{in: "100000d2562047h", wantErr: true},
		{in: "1d0", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := Parse(tt.in)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

var leadingDays = regexp.MustCompile(`^([0-9]+)d`)

// Parse reads text from a config file or a command line. No input may panic
// it. A duration with no day unit reads as the time package reads it, and a
// duration with days is never less than its days, so an overflow cannot turn
// a long time into a short or negative one.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"30d", "1d12h", "7d", "48h", "90m", "1h30m", " 2d ", "0s", "0", "-1h", "+1h", ".5h", "1.h",
		"d", "30days", "1d-1h", "1d+1h", "1d0", "1d.5h", "200000d", "100000d2562047h", "9223372036854775807ns",
		"", " ", "1d 2h", "µs", "1µs", "1d1μs",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Parse(s)
		if err != nil {
			return
		}
		text := strings.TrimSpace(s)
		m := leadingDays.FindStringSubmatch(text)
		if m == nil {
			want, perr := time.ParseDuration(text)
			require.NoError(t, perr, "Parse accepted %q, which the time package refuses", s)
			assert.Equal(t, want, got)
			return
		}
		days, aerr := strconv.Atoi(m[1])
		require.NoError(t, aerr)
		assert.GreaterOrEqual(t, got, time.Duration(days)*24*time.Hour, "Parse(%q)", s)
	})
}
