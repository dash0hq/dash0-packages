// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package pkginspect reads back a built package.
//
// Validation asserts against the artifact rather than against the inputs that
// produced it: the whole point is to catch the step between staging and the
// finished package, which is where format-specific rules turn a correct
// intention into a wrong file. Reading the artifact is also the only way to
// notice that nfpm renders one Replaces field as DEB Replaces and RPM
// Obsoletes.
package pkginspect

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// Package is what a built package declares about itself, normalized across
// formats so assertions can be written once.
type Package struct {
	// Format is "deb" or "rpm".
	Format string
	Path   string

	Name string
	// Version is the upstream version without the packaging revision, which
	// DEB joins into one string and RPM keeps in a separate field.
	Version string
	Release string
	Arch    string

	// Maintainer and Homepage are carried by both formats. Vendor and License
	// are RPM-only: a DEB control file has no field for either, so asserting
	// them on a .deb would assert something the format cannot express.
	Maintainer string
	Homepage   string
	Vendor     string
	License    string

	Provides  []string
	Conflicts []string
	// Replaces is the DEB Replaces field and the RPM Obsoletes field, which
	// are the same declaration under two names.
	Replaces []string
	// Recommends is a weak dependency that apt and dnf install by default but
	// skip when it cannot be satisfied or weak dependencies are turned off.
	Recommends []string
	// Suggests is a weak dependency: it influences what a package manager
	// offers but never what it requires.
	Suggests []string
	// Depends is the DEB Depends field and the RPM Requires field. The RPM
	// side also carries entries rpmbuild generated from the payload, such as
	// rpmlib capabilities and shared library sonames, so this list is longer
	// than what the component declared.
	Depends []string

	// ConfigFiles are absolute paths the package manager treats as
	// configuration, so an operator's edits survive an upgrade.
	ConfigFiles []string
	// LicenseFiles are the files an rpm marks %license. A deb has no such
	// marker, so it is always empty there.
	LicenseFiles []string
	// Files are absolute paths of everything the package installs.
	Files []string
	// Modes is the permission mode of each installed file, keyed by the same
	// absolute path and masked to the low nine bits.
	Modes    map[string]fs.FileMode
	Symlinks []string
	// DirModes is the permission mode of each directory the package installs.
	DirModes map[string]fs.FileMode
	// SHA256 is the hex SHA-256 of each regular file, read from an rpm
	// header. A deb records no digests, so it is nil there.
	SHA256 map[string]string
}

// Open reads a package, choosing the reader by extension.
func Open(path string) (*Package, error) {
	switch ext := strings.ToLower(filepath.Ext(path)); ext {
	case ".deb":
		return openDeb(path)
	case ".rpm":
		return openRPM(path)
	default:
		return nil, fmt.Errorf("not a package: %s", path)
	}
}

// FullVersion is the version as a package manager displays it.
func (p *Package) FullVersion() string {
	if p.Release == "" {
		return p.Version
	}
	return p.Version + "-" + p.Release
}

// HasFile reports whether the package installs an exact path.
func (p *Package) HasFile(path string) bool {
	return slices.Contains(p.Files, path)
}
