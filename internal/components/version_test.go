// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

// orderedSnapshotVersion matches a snapshot version whose time stamp decides
// the comparison before either package manager reaches the commit id.
//
// The dot between git and the time stamp is part of the shape rather than
// decoration. dpkg compares the leading non-digit part of a version first, so
// "+git." outranks "+git", and a version that drops the dot sorts below the
// dotted value it replaces however many digits follow.
var orderedSnapshotVersion = regexp.MustCompile(`^[0-9][^+]*\+git\.[0-9]{14}\.[0-9a-f]{7,40}$`)

// versionOrdersByPublishTime reports whether a version sorts above the version
// it replaces whichever commit the next pin happens to name.
//
// A plain upstream version does, because the registry that issued it already
// ordered it. A snapshot version does only when it carries a YYYYMMDDHHMMSS
// time stamp ahead of the commit id: a commit id is a hash and carries no
// order at all, and dpkg and rpm both read its leading digits as a number, so
// the package built from the next commit sorts below its predecessor roughly
// 95% of the time. Fourteen digits tie only for two commits sharing one
// committer second.
//
// Both separators a snapshot version can be spelled with are examined, not
// just the plus sign this repository uses. Measured on 2026-11-01 with dpkg
// 1.21.23 in debian:12, 0.11.0~git20260911103028.773289df sorts below
// 0.11.0+git.20260911103028.773289df and below a bare 0.11.0, because dpkg
// orders a tilde below the empty string, so the tilde spelling is the one
// shape that looks like the convention and sorts the wrong way.
//
// A rollback version, <superseded>+really<content>, is judged by the version
// it supersedes: dpkg and rpm both sort it above <superseded>, and the content
// after the marker plays no part in either comparison.
func versionOrdersByPublishTime(version string) bool {
	if superseded, _, isRollback := strings.Cut(version, "+really"); isRollback {
		version = superseded
	}
	if !strings.ContainsAny(version, "+~") {
		return true
	}
	return orderedSnapshotVersion.MatchString(version)
}

// pinnedComponent writes pin files for a fake component and returns a Config
// rooted at the packaging directory holding them. An empty value omits the file.
func pinnedComponent(t *testing.T, pins map[string]string) (builder.Config, builder.Component) {
	t.Helper()

	root := t.TempDir()
	dir := filepath.Join(root, "common", "fixture")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range pins {
		if content == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return builder.Config{PackagingDir: root}, builder.Component{Name: "fixture"}
}

// released is the common case: a release.txt and a revision.txt.
func released(t *testing.T, release, revision string) (builder.Config, builder.Component) {
	t.Helper()
	return pinnedComponent(t, map[string]string{"release.txt": release, "revision.txt": revision})
}

func TestWithVersionReadsPins(t *testing.T) {
	cfg, comp := released(t,
		"# renovate: datasource=npm depName=@dash0/opentelemetry\n4.2.13\n",
		"# bump when repackaging\n2\n")

	got, err := WithVersion(cfg, comp)
	if err != nil {
		t.Fatal(err)
	}

	// The revision must stay out of Version: an RPM Version may not contain a
	// hyphen, and the two formats put the revision in different fields.
	if got.Version != "4.2.13" {
		t.Errorf("Version = %q, want 4.2.13", got.Version)
	}
	if got.Release != "2" {
		t.Errorf("Release = %q, want 2", got.Release)
	}
	if v := PackageVersion(got); v != "4.2.13-2" {
		t.Errorf("PackageVersion = %q, want 4.2.13-2", v)
	}
}

func TestWithVersionStripsLeadingV(t *testing.T) {
	cfg, comp := released(t, "v1.2.3\n", "1\n")

	got, err := WithVersion(cfg, comp)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.2.3" {
		t.Errorf("Version = %q, want 1.2.3", got.Version)
	}
}

func TestWithVersionRespectsExplicitOverride(t *testing.T) {
	// An explicit -version is what makes a throwaway build possible, so it must
	// win even when pins exist — and must not pick up their revision.
	cfg, comp := released(t, "4.2.13\n", "2\n")
	cfg.Version = "0.0.0-dev"

	got, err := WithVersion(cfg, comp)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "0.0.0-dev" {
		t.Errorf("Version = %q, want 0.0.0-dev", got.Version)
	}
	if got.Release != "" {
		t.Errorf("Release = %q, want empty", got.Release)
	}
}

func TestWithVersionRejectsBadPins(t *testing.T) {
	cases := []struct {
		name     string
		release  string
		revision string
	}{
		{name: "missing release", release: "", revision: "1\n"},
		{name: "missing revision", release: "1.0.0\n", revision: ""},
		// A revision that is not a positive integer becomes a package version
		// nobody can upgrade past, so it must fail the build instead.
		{name: "non-numeric revision", release: "1.0.0\n", revision: "one\n"},
		{name: "zero revision", release: "1.0.0\n", revision: "0\n"},
		{name: "negative revision", release: "1.0.0\n", revision: "-1\n"},
		{name: "empty revision file", release: "1.0.0\n", revision: "# only a comment\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, comp := released(t, tc.release, tc.revision)
			if _, err := WithVersion(cfg, comp); err == nil {
				t.Fatal("want error, got nil")
			}
		})
	}
}

func TestPackageVersionWithoutRelease(t *testing.T) {
	if v := PackageVersion(builder.Config{Version: "1.0.0"}); v != "1.0.0" {
		t.Errorf("PackageVersion = %q, want 1.0.0", v)
	}
}

// TestComponentPinsAreValid runs the real pins through the real reader, so a
// typo in a checked-in release.txt or revision.txt fails here rather than
// halfway through a build that has already downloaded a distribution.
func TestComponentPinsAreValid(t *testing.T) {
	cfg := builder.Config{PackagingDir: filepath.Join("..", "..", "packaging")}

	for _, comp := range All {
		t.Run(comp.Name, func(t *testing.T) {
			got, err := WithVersion(cfg, comp)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version == "" || got.Release == "" {
				t.Fatalf("Version = %q, Release = %q", got.Version, got.Release)
			}
		})
	}
}

func TestVersionOrdersByPublishTime(t *testing.T) {
	cases := []struct {
		version string
		want    bool
	}{
		{version: "4.2.13", want: true},
		{version: "0.3.2", want: true},
		{version: "0.11.0+git.20260911103028.773289df", want: true},
		{version: "0.11.0+git.20260911103028.773289df7d41ed28764e4ed7525a3a5effc29f3a", want: true},
		{version: "0.11.0+git.773289df", want: false},
		{version: "0.1.0+git.8a67bb85", want: false},
		{version: "0.11.0+773289df", want: false},
		{version: "0.11.0+git2026091.773289df", want: false},
		{version: "0.11.0+git202609110.773289df", want: false},
		{version: "0.11.0+git20260911", want: false},
		{version: "0.11.0+git20260911.", want: false},
		{version: "0.11.0+git20260911.ZZZZZZZZ", want: false},
		{version: "0.11.0+git20260911.773289df", want: false},
		{version: "0.11.0+git20260911103028.773289df", want: false},
		{version: "0.11.0+git.1789122628.773289df", want: false},
		{version: "0.11.0+git.2026091110302.773289df", want: false},
		{version: "0.11.0+git.202609111030288.773289df", want: false},
		{version: "0.11.0+git.20260911103028", want: false},
		{version: "0.11.0+git.20260911103028.", want: false},
		{version: "0.11.0+git.20260911103028.ZZZZZZZZ", want: false},
		{version: "0.11.0~git20260911103028.773289df", want: false},
		{version: "0.11.0~git.20260911103028.773289df", want: false},
		{version: "4.2.14+really4.2.13", want: true},
		{version: "4.2.14+really4.2.13+really4.2.12", want: true},
		{version: "0.11.0+git.20261001120000.abcdef12+really0.11.0+git.20260911103028.773289df", want: true},
		{version: "0.1.0+git.ffee1234+really0.1.0+git.8a67bb85", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.version, func(t *testing.T) {
			if got := versionOrdersByPublishTime(tc.version); got != tc.want {
				t.Errorf("versionOrdersByPublishTime(%q) = %v, want %v", tc.version, got, tc.want)
			}
		})
	}
}

// TestComponentVersionsOrderByPublishTime runs the real pins through the real
// reader and asserts the property the published pool depends on: a package
// this repository builds tomorrow has to sort above the one it published
// today, or apt and dnf keep resolving the package name to the older build.
//
// The check that refuses such a publish outright, with the real dpkg and rpm,
// is repo/merge-published-pool.sh. This test runs earlier,
// on the pull request that writes the version, and needs neither dpkg nor rpm,
// so it catches a release.txt written in a shape that cannot sort.
func TestComponentVersionsOrderByPublishTime(t *testing.T) {
	cfg := builder.Config{PackagingDir: filepath.Join("..", "..", "packaging")}

	for _, comp := range All {
		t.Run(comp.Name, func(t *testing.T) {
			got, err := WithVersion(cfg, comp)
			if err != nil {
				t.Fatal(err)
			}

			if !versionOrdersByPublishTime(got.Version) {
				t.Errorf("Version = %q, which does not sort above the version it replaces; "+
					"a version built from a commit needs a +git.YYYYMMDDHHMMSS. time stamp", got.Version)
			}
		})
	}
}

// TestWithVersionDerivesTheVersionFromAVersionTag covers the preferred setup:
// a single pin, where the tag names both the source and the version.
func TestWithVersionDerivesTheVersionFromAVersionTag(t *testing.T) {
	for _, ref := range []string{"v0.11.0\n", "refs/tags/v0.11.0\n"} {
		cfg, comp := pinnedComponent(t, map[string]string{
			"git-ref.txt":  ref,
			"revision.txt": "1\n",
		})

		got, err := WithVersion(cfg, comp)
		if err != nil {
			t.Fatalf("%q: %v", ref, err)
		}
		if got.Version != "0.11.0" {
			t.Errorf("%q: Version = %q, want 0.11.0", ref, got.Version)
		}
	}
}

// TestWithVersionRejectsTwoVersionPins is the trap this rule exists to close:
// a tag and a release.txt can drift, and the result is a package labelled with
// a version it does not contain.
func TestWithVersionRejectsTwoVersionPins(t *testing.T) {
	cfg, comp := pinnedComponent(t, map[string]string{
		"git-ref.txt":  "v0.11.0\n",
		"release.txt":  "0.11.0+git.20260911103028.773289df\n",
		"revision.txt": "1\n",
	})

	_, err := WithVersion(cfg, comp)
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "delete release.txt") {
		t.Errorf("error should say which file to remove, got %v", err)
	}
}

// TestWithVersionNeedsReleaseWhenTheRefNamesNoVersion covers a commit or branch
// pin, which says nothing about the version inside.
func TestWithVersionNeedsReleaseWhenTheRefNamesNoVersion(t *testing.T) {
	commit := strings.Repeat("a1b2c3d4", 5)

	for _, ref := range []string{commit, "main", "stable"} {
		t.Run(ref, func(t *testing.T) {
			withRelease, comp := pinnedComponent(t, map[string]string{
				"git-ref.txt":  ref + "\n",
				"release.txt":  "0.11.0+git.20260911103028.a1b2c3d4\n",
				"revision.txt": "1\n",
			})
			got, err := WithVersion(withRelease, comp)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != "0.11.0+git.20260911103028.a1b2c3d4" {
				t.Errorf("Version = %q", got.Version)
			}

			withoutRelease, comp := pinnedComponent(t, map[string]string{
				"git-ref.txt":  ref + "\n",
				"revision.txt": "1\n",
			})
			if _, err := WithVersion(withoutRelease, comp); err == nil {
				t.Error("want error without release.txt, got nil")
			}
		})
	}
}

func TestVersionTag(t *testing.T) {
	cases := []struct {
		ref  string
		want string
		ok   bool
	}{
		{ref: "v0.11.0", want: "0.11.0", ok: true},
		{ref: "refs/tags/v1.2.3", want: "1.2.3", ok: true},
		// A ref has to name a version, not merely start with a "v".
		{ref: "vendor-branch", ok: false},
		{ref: "v", ok: false},
		{ref: "main", ok: false},
		{ref: "0.11.0", ok: false},
		{ref: strings.Repeat("a1b2c3d4", 5), ok: false},
	}

	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			cfg, _ := pinnedComponent(t, map[string]string{"git-ref.txt": tc.ref + "\n"})
			dir := filepath.Join(cfg.PackagingDir, "common", "fixture")

			got, ok := versionTag(dir)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (got %q)", ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
