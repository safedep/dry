// Package malysisbundle writes and looks up malicious package verdicts in a
// portable, content-addressable file. See docs/malysis-bundle.md for the layout.
package malysisbundle

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"

	packagev1 "buf.build/gen/go/safedep/api/protocolbuffers/go/safedep/messages/package/v1"
	"github.com/safedep/dry/api/pb"
)

const (
	// FormatVersion identifies the binary layout the writer emits.
	FormatVersion = 1
	// KeyVersion identifies the hash inputs and all package identity fold rules.
	KeyVersion = 1

	magic       = "SDEPBNDL"
	contentKind = 1 // Package and package-version verdicts.
	headerSize  = 24
	fanoutSize  = (1 << 16) * 4
	entrySize   = sha256.Size + 16
)

var order = binary.BigEndian

func packageIdentity(pkg *packagev1.Package, version string) (pb.PackageVersion, error) {
	if pkg.GetEcosystem() == packagev1.Ecosystem_ECOSYSTEM_UNSPECIFIED || pkg.GetName() == "" {
		return pb.PackageVersion{}, errors.New("missing package name or ecosystem")
	}
	if strings.IndexByte(pkg.GetName(), 0) >= 0 || strings.IndexByte(version, 0) >= 0 {
		return pb.PackageVersion{}, errors.New("package name and version cannot contain the key delimiter")
	}
	return pb.NewPackageVersionFromParts(pkg.GetEcosystem(), pkg.GetName(), version), nil
}

func versionIdentity(pv *packagev1.PackageVersion) (pb.PackageVersion, error) {
	if pv.GetVersion() == "" {
		return pb.PackageVersion{}, errors.New("missing package version")
	}
	return packageIdentity(pv.GetPackage(), pv.GetVersion())
}

func entryKey(ecosystem packagev1.Ecosystem, name, version string) [sha256.Size]byte {
	data := strconv.AppendInt(nil, int64(ecosystem), 10)
	data = append(data, 0)
	data = append(data, name...)
	data = append(data, 0)
	data = append(data, version...)
	return sha256.Sum256(data)
}
