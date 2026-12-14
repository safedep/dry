package managed

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	controltowerv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/controltower/v1"
	specv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/policy/spec/v1"
	ctv1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/services/controltower/v1"
	"buf.build/go/protovalidate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/safedep/dry/cloud/endpointsync"
)

// The reader keeps a copy of the label and tenant rules of the API, because
// vet must read cloud.yml without the API contract. When the API changes a
// rule, the copy must change too, or a tool sends a label that the API
// refuses, or refuses a file that the API accepts. The schema holds a copy of
// the label limit, which must match as well.
func TestTheLabelAndTenantRulesMatchTheAPI(t *testing.T) {
	field := func(msg protoreflect.ProtoMessage, name protoreflect.Name) protoreflect.FieldDescriptor {
		fd := msg.ProtoReflect().Descriptor().Fields().ByName(name)
		require.NotNil(t, fd, name)
		return fd
	}
	labelKeyRules, err := protovalidate.ResolveFieldRules(field(&controltowerv1.Label{}, "key"))
	require.NoError(t, err)
	labelValueRules, err := protovalidate.ResolveFieldRules(field(&controltowerv1.Label{}, "value"))
	require.NoError(t, err)
	checkInRules, err := protovalidate.ResolveFieldRules(field(&ctv1.CheckInRequest{}, "labels"))
	require.NoError(t, err)
	tenantRules, err := protovalidate.ResolveFieldRules(field(&specv1.ResolvedPolicyHeader{}, "tenant"))
	require.NoError(t, err)

	assert.Equal(t, labelKeyRules.GetString().GetPattern(), labelKey.String())
	assert.Equal(t, labelKeyRules.GetString().GetMaxLen(), uint64(labelKeyMax))
	assert.Equal(t, labelValueRules.GetString().GetMaxLen(), uint64(labelValueMax))
	assert.Equal(t, checkInRules.GetRepeated().GetMaxItems()-uint64(len(endpointsync.ReportedLabels())), uint64(maxFileLabels))
	assert.Equal(t, tenantRules.GetString().GetMaxLen(), uint64(tenantMax))

	var schema struct {
		Properties struct {
			Labels struct {
				MaxProperties int `json:"maxProperties"`
			} `json:"labels"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(SchemaJSON(), &schema))
	assert.Equal(t, maxFileLabels, schema.Properties.Labels.MaxProperties)
}

// vet reads cloud.yml with this package, and vet allows the API contract only
// in its enrichers and cloud plugins. An import of the API, also through
// another package of dry, breaks the build of vet.
func TestThePackageDoesNotImportTheAPI(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	require.NoError(t, err)
	for _, dep := range strings.Fields(string(out)) {
		assert.False(t, strings.HasPrefix(dep, "buf.build/"), dep)
	}
}
