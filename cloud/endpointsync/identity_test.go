package endpointsync

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"testing"

	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	"github.com/denisbrodbeck/machineid"
	"github.com/safedep/dry/cloud/endpointidentity"
	"github.com/safedep/dry/environment"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEndpointIdentityResolver(t *testing.T) {
	t.Run("uses configured endpoint ID", func(t *testing.T) {
		resolver := NewEndpointIdentityResolver(
			WithEndpointID("my-machine"),
		)

		identity, err := resolver.Resolve()
		require.NoError(t, err)
		assert.Equal(t, "my-machine", identity.GetIdentifier())
		assert.NotEmpty(t, identity.GetMachineId(), "machine_id should be populated")
		assert.NotNil(t, identity.GetMetadata())
		assert.NotEqual(t, controltowerv1.EndpointOS_ENDPOINT_OS_UNSPECIFIED, identity.GetMetadata().GetOs())
		assert.NotEqual(t, controltowerv1.EndpointArch_ENDPOINT_ARCH_UNSPECIFIED, identity.GetMetadata().GetArch())
		assert.NotEmpty(t, identity.GetMetadata().GetHostname())
	})

	t.Run("machine_id is stable across calls", func(t *testing.T) {
		resolver := NewEndpointIdentityResolver(WithEndpointID("test"))

		id1, err := resolver.Resolve()
		require.NoError(t, err)
		id2, err := resolver.Resolve()
		require.NoError(t, err)
		assert.Equal(t, id1.GetMachineId(), id2.GetMachineId())
	})

	t.Run("falls back to hostname when no ID configured", func(t *testing.T) {
		resolver := NewEndpointIdentityResolver()

		identity, err := resolver.Resolve()
		require.NoError(t, err)
		assert.NotEmpty(t, identity.GetIdentifier())
		assert.NotNil(t, identity.GetMetadata())
	})

	t.Run("empty configured ID falls back to hostname", func(t *testing.T) {
		resolver := NewEndpointIdentityResolver(
			WithEndpointID(""),
		)

		identity, err := resolver.Resolve()
		require.NoError(t, err)
		assert.NotEmpty(t, identity.GetIdentifier())
	})

	t.Run("machine_id is derived from configured ID via HMAC-SHA256", func(t *testing.T) {
		const configuredID = "ci-safedep-vet"

		mac := hmac.New(sha256.New, []byte("safedep"))
		mac.Write([]byte(configuredID))
		expected := hex.EncodeToString(mac.Sum(nil))

		identity, err := NewEndpointIdentityResolver(WithEndpointID(configuredID)).Resolve()
		require.NoError(t, err)
		assert.Equal(t, expected, identity.GetMachineId())
	})

	t.Run("machine_id of a configured ID is endpointidentity.MachineID", func(t *testing.T) {
		identity, err := NewEndpointIdentityResolver(WithEndpointID("gh:acme/web")).Resolve()
		require.NoError(t, err)
		assert.Equal(t, endpointidentity.MachineID("gh:acme/web"), identity.GetMachineId())
	})

	t.Run("same configured ID yields same machine_id across resolver instances", func(t *testing.T) {
		id1, err := NewEndpointIdentityResolver(WithEndpointID("stable-ci")).Resolve()
		require.NoError(t, err)
		id2, err := NewEndpointIdentityResolver(WithEndpointID("stable-ci")).Resolve()
		require.NoError(t, err)
		assert.Equal(t, id1.GetMachineId(), id2.GetMachineId())
	})

	t.Run("different configured IDs yield different machine_id", func(t *testing.T) {
		id1, err := NewEndpointIdentityResolver(WithEndpointID("endpoint-a")).Resolve()
		require.NoError(t, err)
		id2, err := NewEndpointIdentityResolver(WithEndpointID("endpoint-b")).Resolve()
		require.NoError(t, err)
		assert.NotEqual(t, id1.GetMachineId(), id2.GetMachineId())
	})

	t.Run("machine_id derived from configured ID does not depend on system machine ID", func(t *testing.T) {
		systemID, err := machineid.ProtectedID("safedep")
		require.NoError(t, err)

		identity, err := NewEndpointIdentityResolver(WithEndpointID("explicit")).Resolve()
		require.NoError(t, err)
		assert.NotEqual(t, systemID, identity.GetMachineId())
	})

	t.Run("without configured ID, machine_id matches system ProtectedID", func(t *testing.T) {
		expected, err := machineid.ProtectedID("safedep")
		require.NoError(t, err)

		identity, err := NewEndpointIdentityResolver().Resolve()
		require.NoError(t, err)
		assert.Equal(t, expected, identity.GetMachineId())
	})
}

// A container often has no /etc/machine-id. The tools of one endpoint must
// still check in under one name when SAFEDEP_ENDPOINT_ID, a CI job or a Pod
// names the endpoint. With nothing to name it, the error must say which
// variable to set, not only that a system file is missing.
func TestDefaultEndpointIdentityResolverNamesTheEndpointWithoutAMachineID(t *testing.T) {
	t.Cleanup(func() { protectedMachineID = machineid.ProtectedID })
	protectedMachineID = func(string) (string, error) {
		return "", fmt.Errorf("machineid: open /etc/machine-id: %w", fs.ErrNotExist)
	}

	cases := []struct {
		name           string
		toolID         string
		variable       string
		userFile       string
		hosts          []environment.Host
		wantIdentifier string
	}{
		{name: "the tool id", toolID: "team/service", wantIdentifier: "team/service"},
		{name: "SAFEDEP_ENDPOINT_ID", variable: "runner-7", hosts: []environment.Host{ciHost}, wantIdentifier: "runner-7"},
		{name: "the user cloud file", userFile: "box-1", wantIdentifier: "box-1"},
		{name: "a CI job", hosts: []environment.Host{ciHost}, wantIdentifier: "gh:safedep/pmg"},
		{name: "a Kubernetes Pod", hosts: []environment.Host{kubernetesHost}, wantIdentifier: "k8s:prod-eu/payments/checkout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateUserCloudFile(t, tc.userFile)
			t.Setenv(EndpointIDEnvVar, tc.variable)

			identity, err := NewDefaultEndpointIdentityResolver(tc.toolID, environment.New(tc.hosts...)).Resolve()

			require.NoError(t, err)
			assert.Equal(t, tc.wantIdentifier, identity.GetIdentifier())
			assert.Equal(t, endpointidentity.MachineID(tc.wantIdentifier), identity.GetMachineId())
		})
	}

	t.Run("nothing names the endpoint", func(t *testing.T) {
		isolateUserCloudFile(t, "")
		t.Setenv(EndpointIDEnvVar, "")

		_, err := NewDefaultEndpointIdentityResolver("", environment.New(selfHostedCI)).Resolve()

		require.ErrorIs(t, err, ErrNoMachineID)
		require.ErrorIs(t, err, fs.ErrNotExist)
		assert.ErrorContains(t, err, "Set "+EndpointIDEnvVar)
	})

	// A caller that does not read SAFEDEP_ENDPOINT_ID, such as a locked tool,
	// must not tell the user to set it.
	t.Run("the host resolver does not name the variable", func(t *testing.T) {
		_, err := NewEndpointIdentityResolver().Resolve()

		require.ErrorIs(t, err, ErrNoMachineID)
		assert.NotContains(t, err.Error(), EndpointIDEnvVar)
	})

	t.Run("an invalid SAFEDEP_ENDPOINT_ID is an error, not the machine id", func(t *testing.T) {
		t.Setenv(EndpointIDEnvVar, "runner 7")

		_, err := NewDefaultEndpointIdentityResolver("", nil).Resolve()

		require.ErrorIs(t, err, ErrInvalidEndpointID)
		assert.NotErrorIs(t, err, ErrNoMachineID)
	})
}

// With nothing set, the identity is the host: its name and its machine id.
func TestDefaultEndpointIdentityResolverFallsBackToTheMachine(t *testing.T) {
	t.Cleanup(func() { protectedMachineID = machineid.ProtectedID })
	protectedMachineID = func(string) (string, error) { return "machine-hash", nil }
	isolateUserCloudFile(t, "")
	t.Setenv(EndpointIDEnvVar, "")

	identity, err := NewDefaultEndpointIdentityResolver("", environment.New(selfHostedCI)).Resolve()

	require.NoError(t, err)
	hostname, err := os.Hostname()
	require.NoError(t, err)
	assert.Equal(t, hostname, identity.GetIdentifier())
	assert.Equal(t, "machine-hash", identity.GetMachineId())
}
