package verifier

import (
	"testing"

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pin names a repository id, a workflow and one ref kind. A release passes only when its certificate
// carries each of them exactly, so a person who can write releases but not the pinned workflow cannot
// ship an archive that the CLI installs.
func TestIdentityMatchesEachCertificateFieldExactly(t *testing.T) {
	pin, err := ParsePin("safedep/pmg", "951643407", ".github/workflows/goreleaser.yml", "refs/tags/v*")
	require.NoError(t, err)
	const commit = "2bbc9d622193ca5eb0481534346dd22ddc72bb0e"
	id, err := pin.Identity("refs/tags/v0.37.0", commit)
	require.NoError(t, err)

	good := certificate.Summary{
		SubjectAlternativeName: "https://github.com/safedep/pmg/.github/workflows/goreleaser.yml@refs/tags/v0.37.0",
		Extensions: certificate.Extensions{
			Issuer:                     "https://token.actions.githubusercontent.com",
			SourceRepositoryIdentifier: "951643407",
			SourceRepositoryRef:        "refs/tags/v0.37.0",
			SourceRepositoryDigest:     commit,
		},
	}
	tests := []struct {
		name   string
		mutate func(*certificate.Summary)
		ok     bool
	}{
		{name: "the pinned workflow at the tag", mutate: func(*certificate.Summary) {}, ok: true},
		{
			name: "the pinned workflow at another commit",
			mutate: func(s *certificate.Summary) {
				s.SourceRepositoryDigest = "1ec3e871b52d9b0783d55e07d05f456a6b461755"
			},
		},
		{
			name: "another workflow of the same repository",
			mutate: func(s *certificate.Summary) {
				s.SubjectAlternativeName = "https://github.com/safedep/pmg/.github/workflows/ci.yml@refs/tags/v0.37.0"
			},
		},
		{
			name: "a fork with the same workflow path",
			mutate: func(s *certificate.Summary) {
				s.SubjectAlternativeName = "https://github.com/evil/pmg/.github/workflows/goreleaser.yml@refs/tags/v0.37.0"
			},
		},
		{
			name:   "a repository that took the name after a rename",
			mutate: func(s *certificate.Summary) { s.SourceRepositoryIdentifier = "999999999" },
		},
		{
			name: "the workflow from a branch",
			mutate: func(s *certificate.Summary) {
				s.SubjectAlternativeName = "https://github.com/safedep/pmg/.github/workflows/goreleaser.yml@refs/heads/main"
				s.SourceRepositoryRef = "refs/heads/main"
			},
		},
		{
			name: "a SAN that only starts with the pinned value",
			mutate: func(s *certificate.Summary) {
				s.SubjectAlternativeName += "-evil"
			},
		},
		{
			name:   "another OIDC issuer",
			mutate: func(s *certificate.Summary) { s.Issuer = "https://accounts.google.com" },
		},
		{
			name:   "no repository id",
			mutate: func(s *certificate.Summary) { s.SourceRepositoryIdentifier = "" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := good
			tt.mutate(&s)
			err := id.Match(s)
			if tt.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// vet v2 releases from a protected branch. A tag ref, or another branch, is not that pin.
func TestPinIdentityRefusesARefOfAnotherKind(t *testing.T) {
	branch, err := ParsePin("safedep/vet", "583528771", ".github/workflows/release-edge.yml", "refs/heads/v2")
	require.NoError(t, err)
	tag, err := ParsePin("safedep/pmg", "951643407", ".github/workflows/goreleaser.yml", "refs/tags/v*")
	require.NoError(t, err)

	tests := []struct {
		name string
		pin  Pin
		ref  string
		ok   bool
	}{
		{name: "branch pin, the branch", pin: branch, ref: "refs/heads/v2", ok: true},
		{name: "branch pin, another branch", pin: branch, ref: "refs/heads/main"},
		{name: "branch pin, a branch with the name as prefix", pin: branch, ref: "refs/heads/v2-evil"},
		{name: "branch pin, a tag", pin: branch, ref: "refs/tags/v2.0.0"},
		{name: "tag pin, a tag", pin: tag, ref: "refs/tags/v1.2.3", ok: true},
		{name: "tag pin, a tag without the prefix", pin: tag, ref: "refs/tags/1.2.3"},
		{name: "tag pin, the bare prefix", pin: tag, ref: "refs/tags/v"},
		{name: "tag pin, a branch", pin: tag, ref: "refs/heads/v1.2.3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := tt.pin.Identity(tt.ref, "2bbc9d622193ca5eb0481534346dd22ddc72bb0e")
			if !tt.ok {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.ref, id.Ref)
			assert.Equal(t, tt.pin.RepositoryID, id.RepositoryID)
			assert.Equal(t, GitHubActionsIssuer, id.Issuer)
			assert.Equal(t, "https://github.com/"+tt.pin.Repository+"/"+tt.pin.Workflow+"@"+tt.ref, id.SAN)
		})
	}
}

func TestParsePinRefusesARefThatIsNotOneKind(t *testing.T) {
	tests := []struct {
		ref string
		ok  bool
	}{
		{ref: "refs/tags/v*", ok: true},
		{ref: "refs/tags/v2.0.0-alpha.*", ok: true},
		{ref: "refs/heads/v2", ok: true},
		{ref: "refs/tags/v*x*"},
		{ref: "refs/heads/*"},
		{ref: "refs/heads/"},
		{ref: "refs/pull/1/merge"},
		{ref: "v*"},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			_, err := ParsePin("safedep/cli", "1156040193", ".github/workflows/goreleaser.yml", tt.ref)
			if tt.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// sigstore-go skips an expected extension that is empty. An identity built by hand with no commit must
// fail, or it would accept a bundle from any commit. Only ManifestIdentity allows any commit.
func TestIdentityWithoutACommitMatchesNothing(t *testing.T) {
	s := certificate.Summary{
		SubjectAlternativeName: "https://github.com/safedep/pmg/.github/workflows/goreleaser.yml@refs/tags/v0.37.0",
		Extensions: certificate.Extensions{
			Issuer:                     GitHubActionsIssuer,
			SourceRepositoryIdentifier: "951643407",
			SourceRepositoryRef:        "refs/tags/v0.37.0",
			SourceRepositoryDigest:     "2bbc9d622193ca5eb0481534346dd22ddc72bb0e",
		},
	}
	id := Identity{SAN: s.SubjectAlternativeName, Issuer: GitHubActionsIssuer, RepositoryID: "951643407", Ref: "refs/tags/v0.37.0"}
	assert.ErrorContains(t, id.Match(s), "no commit")

	m, err := ManifestIdentity()
	require.NoError(t, err)
	assert.NoError(t, m.Match(certificate.Summary{
		SubjectAlternativeName: "https://github.com/safedep/packages/.github/workflows/publish.yml@refs/heads/main",
		Extensions: certificate.Extensions{
			Issuer:                     GitHubActionsIssuer,
			SourceRepositoryIdentifier: "1486700082",
			SourceRepositoryRef:        "refs/heads/main",
			SourceRepositoryDigest:     "3333333333333333333333333333333333333333",
		},
	}))
}
