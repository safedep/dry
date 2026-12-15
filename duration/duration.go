// Package duration reads durations with a day unit. A config key or a flag
// of a SafeDep tool can hold a time of days, such as a trust expiry or the
// stale time of a policy, and the time package has no day unit.
package duration

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	day = 24 * time.Hour

	// maxDays keeps the days inside time.Duration, which holds about
	// 106,751 days.
	maxDays = 100000
)

var dayPattern = regexp.MustCompile(`^([0-9]+)d(.*)$`)

// Parse reads a duration as time.ParseDuration does, and also accepts a
// leading day unit: "30d", "1d12h". A day is 24 hours. The part after the
// days has a unit and no sign, so a duration with days is never less than its
// days, and a JSON Schema pattern can match the same text.
func Parse(s string) (time.Duration, error) {
	match := dayPattern.FindStringSubmatch(s)
	if match == nil {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: use a number and a unit, e.g. 30d, 12h or 90m", s)
		}
		return d, nil
	}

	days, err := strconv.Atoi(match[1])
	if err != nil || days > maxDays {
		return 0, fmt.Errorf("invalid duration %q: use at most %d days", s, maxDays)
	}
	total := time.Duration(days) * day
	if match[2] == "" {
		return total, nil
	}
	rest, err := time.ParseDuration(match[2])
	// The sum must stay inside time.Duration. A sum that overflows is
	// negative, and a caller that checks a range can miss it.
	if err != nil || match[2] == "0" || strings.ContainsAny(match[2][:1], "+-") || rest > math.MaxInt64-total {
		return 0, fmt.Errorf("invalid duration %q: use a number and a unit, e.g. 30d, 12h or 90m", s)
	}
	return total + rest, nil
}
