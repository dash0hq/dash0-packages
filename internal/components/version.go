// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

// Version numbers are per component, not per repository: a package's version is
// the version of the distribution inside it, so an operator reading
// `dpkg -l` or `rpm -q` sees which distribution they are running without a
// mapping table. The packaging revision distinguishes packages built from the
// same distribution version.
//
// The two live in separate files because they have different owners: Renovate
// rewrites release.txt when a distribution is published, and a human bumps
// revision.txt when the packaging around an unchanged distribution changes.

// commonDir is the per-component directory under packaging/common holding the
// component's pins and its static payload.
func commonDir(cfg builder.Config, component string) string {
	return filepath.Join(cfg.PackagingDir, "common", component)
}

// WithVersion returns cfg with Version and Release set from the component's
// pins, unless the caller already set Version — an explicit -version overrides,
// which is what makes a throwaway test build possible.
//
// Release stays out of Version deliberately: it is the DEB "-N" revision and
// the RPM Release field, and an RPM Version may not contain a hyphen.
func WithVersion(cfg builder.Config, comp builder.Component) (builder.Config, error) {
	if cfg.Version != "" {
		return cfg, nil
	}

	dir := commonDir(cfg, comp.Name)

	version, err := pinnedRelease(dir, comp.Name)
	if err != nil {
		return cfg, err
	}

	revision, err := readRevision(filepath.Join(dir, "revision.txt"))
	if err != nil {
		return cfg, fmt.Errorf("%s: %w", comp.Name, err)
	}

	cfg.Version = strings.TrimPrefix(version, "v")
	cfg.Release = revision
	return cfg, nil
}

// pinnedRelease returns the version a component's package reports.
//
// A component built from source pins a git ref; when that ref is a version tag
// it already says which version is inside, so it is the only pin needed. A
// release.txt exists only for the cases a tag cannot express — a component
// fetched from a registry rather than a repository, or one built from a commit
// because the fix it needs is not in any release yet.
//
// The two are mutually exclusive rather than cross-checked: two pins that can
// disagree eventually do, and the failure is a package labelled with a version
// it does not contain.
func pinnedRelease(dir, component string) (string, error) {
	tag, hasTag := versionTag(dir)

	// The digests a release.txt may pin are checked by the component's build;
	// only the version is needed here.
	pin, err := fetch.ReadReleasePin(filepath.Join(dir, "release.txt"))
	version := pin.Version
	switch {
	case hasTag && err == nil:
		return "", fmt.Errorf(
			"%s: git-ref.txt pins tag v%s, so release.txt (%q) is a second version "+
				"that can drift from it; delete release.txt", component, tag, version)
	case hasTag:
		return tag, nil
	case err != nil:
		return "", fmt.Errorf("%s: %w", component, err)
	}
	return version, nil
}

// versionTag reports the version a component's git ref names, when the ref is
// a version tag. A branch or a commit names no version.
func versionTag(dir string) (string, bool) {
	ref, err := fetch.ReadPinnedVersion(filepath.Join(dir, "git-ref.txt"))
	if err != nil {
		return "", false
	}
	ref = strings.TrimPrefix(ref, "refs/tags/")
	version, ok := strings.CutPrefix(ref, "v")
	if !ok || version == "" || !(version[0] >= '0' && version[0] <= '9') {
		return "", false
	}
	return version, true
}

// PackageVersion is the version as a package manager displays it: the DEB
// version string, and the RPM version-release pair joined the same way.
func PackageVersion(cfg builder.Config) string {
	if cfg.Release == "" {
		return cfg.Version
	}
	return cfg.Version + "-" + cfg.Release
}

// readRevision reads revision.txt, which must hold a positive integer. Anything
// else is a typo that would otherwise become a package version nobody can
// upgrade past.
func readRevision(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading packaging revision: %w", err)
	}

	var revision string
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		revision = line
	}

	n, err := strconv.Atoi(revision)
	if err != nil || n < 1 {
		return "", fmt.Errorf("packaging revision in %s must be a positive integer, got %q", path, revision)
	}
	return revision, nil
}
