package endpointsync

import (
	"errors"

	errorv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/error/v1"
	"google.golang.org/grpc/codes"

	"github.com/safedep/dry/usefulerror"
)

var (
	// ErrMissingTransport is returned when no transport is provided.
	ErrMissingTransport = errors.New("endpointsync: transport is required")

	// ErrMissingIdentity is returned when no identity resolver is provided.
	ErrMissingIdentity = errors.New("endpointsync: identity resolver is required")

	// ErrWALOpen is returned when the WAL database cannot be opened.
	ErrWALOpen = errors.New("endpointsync: failed to open WAL database")

	// ErrWALFull is returned by Emit() when pending events reach MaxPending.
	// Tools must handle this gracefully and continue operating without sync.
	ErrWALFull = errors.New("endpointsync: WAL is full, sync required before emitting more events")

	// ErrNotEntitled is returned by Sync when the tenant has no entitlement
	// for endpoint sync. Sync has already dropped every pending event, so the
	// log does not grow while the subscription stays expired.
	ErrNotEntitled = errors.New("endpointsync: the tenant has no entitlement for endpoint sync")
)

// isEntitlementDenial reports whether err is the PermissionDenied status that
// the server returns for a tenant with no entitlement. A PermissionDenied with
// another reason, such as a key with no role, is not.
func isEntitlementDenial(err error) bool {
	if code, ok := usefulerror.GRPCCode(err); !ok || code != codes.PermissionDenied {
		return false
	}
	reason, ok := usefulerror.ReasonOf(err)
	return ok && reason == errorv1.ErrorReason_ERROR_REASON_ENTITLEMENT_NOT_AVAILABLE
}
