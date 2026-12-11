package endpointidentity

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidEndpointID is returned for an endpoint id that is empty, holds
// white space or a control character, is not valid UTF-8, or is longer than
// SafeDep Cloud accepts. endpointsync.ErrInvalidEndpointID is the same value.
// The text names endpointsync, because tools show it and match on it there.
var ErrInvalidEndpointID = errors.New("endpointsync: invalid endpoint id")

// maxEndpointIDLength is the max_len of EndpointIdentity.identifier in the
// SafeDep API. A longer id fails each sync and check-in.
const maxEndpointIDLength = 200

// ValidateEndpointID returns an error that wraps ErrInvalidEndpointID when
// id is empty, holds white space, a control character or a format character
// (Unicode category Cf, such as a byte order mark or a zero width space), is
// not valid UTF-8, or is longer than 200 characters. A value with a trailing
// new line, a space or an invisible character usually comes from a script or
// an editor. Each such value would name a different endpoint from the one
// that the operator meant, and a person cannot see the difference.
func ValidateEndpointID(id string) error {
	switch {
	case id == "":
		return fmt.Errorf("%w: it is empty", ErrInvalidEndpointID)
	case !utf8.ValidString(id):
		return fmt.Errorf("%w: it is not valid UTF-8", ErrInvalidEndpointID)
	case utf8.RuneCountInString(id) > maxEndpointIDLength:
		return fmt.Errorf("%w: it is longer than %d characters", ErrInvalidEndpointID, maxEndpointIDLength)
	case strings.IndexFunc(id, invisibleRune) >= 0:
		return fmt.Errorf("%w: %q holds white space, a control character or a format character", ErrInvalidEndpointID, id)
	}
	return nil
}

func invisibleRune(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}
