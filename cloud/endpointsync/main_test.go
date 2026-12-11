package endpointsync

import (
	"os"
	"testing"
)

// TestMain gives every test a host whose user cloud file names no endpoint.
// The user cloud file and the managed sources of the developer would change
// what ResolveEndpointID returns. A test that needs a stored id calls
// useUserEndpointID.
func TestMain(m *testing.M) {
	readUserEndpointID = func() (string, error) { return "", nil }
	os.Exit(m.Run())
}
