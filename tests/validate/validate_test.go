// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build validate

// Package validate asserts against built packages.
//
// These assertions deliberately restate what each package is supposed to be,
// rather than deriving it from internal/components. A validation suite that
// asks the code under test what it intended cannot catch the case where the
// intention itself changed, which is most of what a reviewer wants caught: a
// drop-in renamed, a virtual name dropped, a payload path moved. Restating
// costs a little duplication and buys an independent check.
package validate

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/dash0hq/dash0-packages/internal/fetch"
	"github.com/dash0hq/dash0-packages/internal/pkginspect"
)

var packagesDir = flag.String("packages-dir", defaultPackagesDir(),
	"directory holding the built packages to validate")

func defaultPackagesDir() string {
	if dir := os.Getenv("DASH0_PACKAGES_DIR"); dir != "" {
		return dir
	}
	return filepath.Join("..", "..", "build", "packages")
}

// Package identity, which every Dash0 package carries.
const (
	wantMaintainer = "Dash0 Inc. <support@dash0.com>"
	wantHomepage   = "https://github.com/dash0hq/dash0-packages"
	wantVendor     = "Dash0"
	wantLicense    = "Apache-2.0"

	pythonPayloadRoot = "/usr/lib/opentelemetry/python/glibc"
)

// pythonABIExceptions names the import packages in the Python payload whose
// shared object may be built for a single interpreter version. It mirrors
// abiExceptions in internal/fetch/pypi.go, which permits PyYAML because
// PyYAML imports its accelerator inside a try block and falls back to a
// complete pure-Python implementation when that import fails. Every other
// shared object has to carry the stable ABI, or the package would work on one
// Python version only.
var pythonABIExceptions = map[string]struct{}{"yaml": {}}

// spec is what one component's package must be.
type spec struct {
	component string
	name      string
	// displaces is the concrete upstream package this one stands in for. The
	// virtual name it must provide is this plus the interface generation.
	displaces        string
	generation       string
	noarch           bool
	suggestsInjector bool
	// depends are hard dependencies besides dash0-keyring, which every
	// package but the keyring itself carries.
	depends []string
	// recommends are the packages this one must recommend, and the only ones.
	recommends []string
	// dropIn is the conf.d file the package owns, empty for the injector.
	dropIn string
	// manPage is the section 8 page, installed at the upstream path because
	// this package owns the files of the package it replaces.
	manPage        string
	shipsNoManPage bool
	// requiredFiles are paths the package is useless without.
	requiredFiles []string
	// configFiles are paths that must ship marked as configuration.
	configFiles []string
	// plainFiles are paths under /etc that must ship unmarked, so that
	// removing the package removes them whether or not they were edited.
	plainFiles        []string
	ownedPathPrefixes []string
}

var specs = []spec{
	{
		component:  "injector",
		name:       "dash0-injector",
		displaces:  "opentelemetry-injector",
		generation: "1",
		manPage:    "/usr/share/man/man8/opentelemetry-injector.8.gz",
		requiredFiles: []string{
			"/usr/lib/opentelemetry/injector/libotelinject.so",
			"/etc/opentelemetry/injector/injector.conf",
			"/etc/opentelemetry/injector/default_env.conf",
		},
	},
	{
		component:        "dotnet",
		name:             "dash0-dotnet-autoinstrumentation",
		displaces:        "opentelemetry-dotnet-autoinstrumentation",
		generation:       "1",
		suggestsInjector: true,
		dropIn:           "/etc/opentelemetry/injector/conf.d/dotnet.conf",
		manPage:          "/usr/share/man/man8/opentelemetry-dotnet.8.gz",
		requiredFiles: []string{
			// Under glibc/, not the prefix: the drop-in names the prefix and
			// the injector appends the libc flavour. These three are what the
			// injector stats before it agrees to attach; missing any of them
			// is a package that installs cleanly and instruments nothing.
			"/usr/lib/opentelemetry/dotnet/glibc/net/OpenTelemetry.AutoInstrumentation.StartupHook.dll",
			"/usr/lib/opentelemetry/dotnet/glibc/instrument.sh",
			"/usr/lib/opentelemetry/dotnet/glibc/net/net6.0/OpenTelemetry.AutoInstrumentation.dll",
			// The only record of which distribution release is installed: the
			// profiler reports upstream's version, not the release tag. The
			// end-to-end suite reads this to tie telemetry back to the pin.
			"/usr/lib/opentelemetry/dotnet/glibc/VERSION",
			// Written by the build, not the release: the agent reads the
			// dash0.package.* resource attributes from it.
			"/usr/lib/opentelemetry/dotnet/glibc/dash0-resource-attributes.txt",
		},
		configFiles: []string{
			"/etc/opentelemetry/dotnet/otel-config.yaml",
		},
	},
	{
		component:        "java",
		name:             "dash0-java-autoinstrumentation",
		displaces:        "opentelemetry-java-autoinstrumentation",
		generation:       "1",
		noarch:           true,
		suggestsInjector: true,
		dropIn:           "/etc/opentelemetry/injector/conf.d/java.conf",
		manPage:          "/usr/share/man/man8/opentelemetry-java.8.gz",
		requiredFiles: []string{
			"/usr/lib/opentelemetry/java/opentelemetry-javaagent.jar",
			"/usr/lib/opentelemetry/java/dash0-resource-attributes.properties",
		},
		configFiles: []string{
			"/etc/opentelemetry/java/otel-config.yaml",
		},
	},
	{
		component:        "nodejs",
		name:             "dash0-nodejs-autoinstrumentation",
		displaces:        "opentelemetry-nodejs-autoinstrumentation",
		generation:       "1",
		noarch:           true,
		suggestsInjector: true,
		dropIn:           "/etc/opentelemetry/injector/conf.d/nodejs.conf",
		manPage:          "/usr/share/man/man8/opentelemetry-nodejs.8.gz",
		requiredFiles: []string{
			"/usr/lib/opentelemetry/nodejs/register.js",
			"/usr/lib/opentelemetry/nodejs/node_modules/@dash0/opentelemetry/package.json",
		},
		// Upstream's package ships a declarative configuration file here; an
		// operator's edits to it must survive upgrades and a swap.
		configFiles: []string{
			"/etc/opentelemetry/nodejs/otel-config.yaml",
		},
	},
	{
		component:        "python",
		name:             "dash0-python-autoinstrumentation",
		displaces:        "opentelemetry-python-autoinstrumentation",
		generation:       "1",
		suggestsInjector: true,
		dropIn:           "/etc/opentelemetry/injector/conf.d/python.conf",
		manPage:          "/usr/share/man/man8/opentelemetry-python.8.gz",
		requiredFiles: []string{
			// Under glibc/, not the prefix: the drop-in names the prefix and
			// the injector appends the libc flavour. Being off by this one
			// directory level is the most likely way to ship a package that
			// installs cleanly and instruments nothing.
			"/usr/lib/opentelemetry/python/glibc/sitecustomize.py",
			"/usr/lib/opentelemetry/python/glibc/all-dependencies.txt",
			"/usr/lib/opentelemetry/python/glibc/dash0/opentelemetry/injector/sitecustomize.py",
			"/usr/lib/opentelemetry/python/glibc/dash0/opentelemetry/injector/all-dependencies.txt",
		},
		configFiles: []string{
			"/etc/opentelemetry/python/otel-config.yaml",
		},
	},
	{
		component:        "ruby",
		name:             "dash0-ruby-autoinstrumentation",
		displaces:        "opentelemetry-ruby-autoinstrumentation",
		generation:       "1",
		suggestsInjector: true,
		dropIn:           "/etc/opentelemetry/injector/conf.d/ruby.conf",
		manPage:          "/usr/share/man/man8/opentelemetry-ruby.8.gz",
		requiredFiles: []string{
			// The injector requires this exact file name under the libc
			// directory, so it is the package's whole interface.
			"/usr/lib/opentelemetry/ruby/glibc/opentelemetry-auto-instrumentation.rb",
		},
		configFiles: []string{
			"/etc/opentelemetry/ruby/otel-config.yaml",
		},
	},
	{
		component:      "keyring",
		name:           "dash0-keyring",
		noarch:         true,
		shipsNoManPage: true,
		requiredFiles: []string{
			"/usr/share/keyrings/dash0-archive-keyring.pgp",
			"/etc/apt/sources.list.d/dash0.sources",
			"/etc/pki/rpm-gpg/RPM-GPG-KEY-dash0",
			"/etc/yum.repos.d/dash0.repo",
			"/usr/share/doc/dash0-keyring/README.md",
		},
		plainFiles: []string{
			"/etc/apt/sources.list.d/dash0.sources",
			"/etc/yum.repos.d/dash0.repo",
		},
		ownedPathPrefixes: []string{
			"/usr/share/keyrings/",
			"/etc/apt/sources.list.d/",
			"/etc/pki/rpm-gpg/",
			"/etc/yum.repos.d/",
			"/usr/share/doc/",
			"/usr/share/licenses/dash0-keyring/",
		},
	},
	{
		component:      "opentelemetry",
		name:           "dash0-opentelemetry",
		noarch:         true,
		shipsNoManPage: true,
		depends:        []string{"dash0-injector"},
		// The concrete Dash0 names, never the upstream virtual ones, which an
		// upstream package could satisfy.
		recommends: []string{
			"dash0-dotnet-autoinstrumentation",
			"dash0-java-autoinstrumentation",
			"dash0-nodejs-autoinstrumentation",
			"dash0-python-autoinstrumentation",
			"dash0-ruby-autoinstrumentation",
		},
		requiredFiles: []string{
			"/usr/share/doc/dash0-opentelemetry/README.md",
		},
	},
}

func (s spec) virtual() string { return s.displaces + s.generation }

// wantArch maps a build architecture to what each format calls it.
func (s spec) wantArch(format, arch string) string {
	if s.noarch {
		if format == "deb" {
			return "all"
		}
		return "noarch"
	}
	if format == "deb" {
		return arch
	}
	return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[arch]
}

// architectures a per-arch package is built for.
var architectures = []string{"amd64", "arm64"}

// found indexes every package in the directory by name, format and arch.
type found map[string]*pkginspect.Package

func key(name, format, arch string) string { return name + "/" + format + "/" + arch }

func load(t *testing.T) found {
	t.Helper()

	entries, err := os.ReadDir(*packagesDir)
	if err != nil {
		t.Fatalf("cannot read %s: %v\nRun `make packages` first.", *packagesDir, err)
	}

	index := found{}
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if ext != ".deb" && ext != ".rpm" {
			continue
		}
		pkg, err := pkginspect.Open(filepath.Join(*packagesDir, entry.Name()))
		if err != nil {
			t.Fatalf("%s: %v", entry.Name(), err)
		}
		index[key(pkg.Name, pkg.Format, pkg.Arch)] = pkg
	}

	if len(index) == 0 {
		t.Fatalf("no packages in %s. Run `make packages` first.", *packagesDir)
	}
	return index
}

// eachPackage runs fn for every (spec, format, arch) that should exist.
func eachPackage(t *testing.T, fn func(t *testing.T, s spec, pkg *pkginspect.Package)) {
	t.Helper()
	index := load(t)

	for _, s := range specs {
		for _, format := range []string{"deb", "rpm"} {
			arches := architectures
			if s.noarch {
				arches = []string{""}
			}
			for _, arch := range arches {
				wantArch := s.wantArch(format, arch)
				label := fmt.Sprintf("%s/%s/%s", s.component, format, wantArch)

				pkg, ok := index[key(s.name, format, wantArch)]
				if !ok {
					// Missing is a failure, not a skip: a suite that quietly
					// validates three of the twelve packages it should have
					// looked at reports success for a broken build.
					t.Errorf("%s: no package built", label)
					continue
				}
				t.Run(label, func(t *testing.T) { fn(t, s, pkg) })
			}
		}
	}
}

func TestIdentity(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		if pkg.Maintainer != wantMaintainer {
			t.Errorf("Maintainer = %q, want %q", pkg.Maintainer, wantMaintainer)
		}
		if pkg.Homepage != wantHomepage {
			t.Errorf("Homepage = %q, want %q", pkg.Homepage, wantHomepage)
		}

		// A DEB control file has no Vendor or License field, so asserting them
		// on a .deb would assert something the format cannot express. On RPM
		// they are exactly what a stock builder would get wrong, by shipping
		// Vendor: OpenTelemetry.
		if pkg.Format == "rpm" {
			if pkg.Vendor != wantVendor {
				t.Errorf("Vendor = %q, want %q", pkg.Vendor, wantVendor)
			}
			if pkg.License != wantLicense {
				t.Errorf("License = %q, want %q", pkg.License, wantLicense)
			}
		}
	})
}

func TestVersionMatchesThePins(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		version, release := readPins(t, s.component)

		if pkg.Version != version {
			t.Errorf("Version = %q, want %q from the pins", pkg.Version, version)
		}
		// The revision must stay out of Version: an RPM Version may not
		// contain a hyphen, and the two formats put it in different fields.
		if pkg.Release != release {
			t.Errorf("Release = %q, want %q from revision.txt", pkg.Release, release)
		}
		if strings.Contains(pkg.Version, "-") && pkg.Format == "rpm" {
			t.Errorf("RPM Version %q contains a hyphen, which rpm does not allow", pkg.Version)
		}
	})
}

// TestVendorRelations is the contract that makes these vendor packages work at
// all: provide the virtual interface name, displace the concrete upstream one.
func TestVendorRelations(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		if s.displaces == "" {
			for _, provided := range pkg.Provides {
				if provided != s.name {
					t.Errorf("Provides %q, but this package stands in for no upstream package",
						provided)
				}
			}
			for name, rel := range map[string][]string{
				"Conflicts": pkg.Conflicts, "Replaces": pkg.Replaces,
			} {
				if len(rel) != 0 {
					t.Errorf("%s = %v, but this package stands in for no upstream package",
						name, rel)
				}
			}
		} else {
			if !slices.Contains(pkg.Provides, s.virtual()) {
				t.Errorf("Provides = %v, must include the virtual name %q", pkg.Provides, s.virtual())
			}
			// The generation suffix is a SONAME-style interface number, not a
			// version. Providing the unsuffixed name would claim to be upstream's
			// package rather than a replacement for it.
			if slices.Contains(pkg.Provides, s.displaces) {
				t.Errorf("Provides must not include the concrete upstream name %q", s.displaces)
			}
			if !slices.Contains(pkg.Conflicts, s.displaces) {
				t.Errorf("Conflicts = %v, must include %q", pkg.Conflicts, s.displaces)
			}
			// nfpm renders one Replaces field as DEB Replaces and RPM Obsoletes.
			// Reading it back per format is the only way to know both landed.
			if !slices.Contains(pkg.Replaces, s.displaces) {
				t.Errorf("Replaces/Obsoletes = %v, must include %q", pkg.Replaces, s.displaces)
			}
		}

		wantSuggest := "opentelemetry-injector1"
		if got := slices.Contains(pkg.Suggests, wantSuggest); got != s.suggestsInjector {
			t.Errorf("Suggests %q = %v, want %v (Suggests = %v)",
				wantSuggest, got, s.suggestsInjector, pkg.Suggests)
		}

		for _, dep := range s.depends {
			if !slices.Contains(pkg.Depends, dep) {
				t.Errorf("Depends/Requires = %v, must include %q", pkg.Depends, dep)
			}
		}

		// nfpm renders one Recommends field as DEB Recommends and RPM
		// Recommends, so reading it back per format is the only way to know
		// both landed.
		if got, want := slices.Sorted(slices.Values(pkg.Recommends)), slices.Sorted(slices.Values(s.recommends)); !slices.Equal(got, want) {
			t.Errorf("Recommends = %v, want %v", got, want)
		}

		// nfpm renders one Depends field as DEB Depends and RPM Requires, so
		// reading it back per format is the only way to know both landed. The
		// keyring package is the one that must not require itself.
		const keyring = "dash0-keyring"
		switch requires := slices.Contains(pkg.Depends, keyring); {
		case s.name == keyring && requires:
			t.Errorf("Depends/Requires = %v, which names the package itself", pkg.Depends)
		case s.name != keyring && !requires:
			t.Errorf("Depends/Requires = %v, must include %q so the certificate "+
				"ends up owned by a package that upgrades it", pkg.Depends, keyring)
		}
	})
}

// TestPayloadIsReadable checks that every installed file and every directory
// on the path to it can be read by the user the instrumented workload runs as.
func TestPayloadIsReadable(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		for _, f := range pkg.Files {
			if slices.Contains(pkg.Symlinks, f) {
				continue
			}
			mode, ok := pkg.Modes[f]
			if !ok {
				t.Errorf("%s reports no mode for %s", pkg.Format, f)
				continue
			}
			if mode&0o004 != 0o004 {
				t.Errorf("%s is installed %04o, which a workload running as a "+
					"service user cannot read", f, mode)
			}
		}

		for dir, mode := range pkg.DirModes {
			if mode&0o005 != 0o005 {
				t.Errorf("%s is installed %04o, so a workload running as a "+
					"service user cannot reach what is inside it", dir, mode)
			}
		}
	})
}

func TestArchitecture(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		// eachPackage already found this package by its architecture, so the
		// value is right by construction; what is worth asserting is that a
		// noarch package really carries no compiled object, which is the
		// property the noarch claim rests on.
		if !s.noarch {
			return
		}
		for _, f := range pkg.Files {
			if strings.HasSuffix(f, ".so") || strings.Contains(f, ".so.") {
				t.Errorf("%s is declared architecture-independent but ships %s", pkg.Name, f)
			}
		}
	})
}

func TestLayout(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		for _, required := range s.requiredFiles {
			if !pkg.HasFile(required) {
				t.Errorf("missing %s", required)
			}
		}
		switch {
		case s.shipsNoManPage && s.manPage != "":
			t.Errorf("declares shipsNoManPage and also names the man page %q", s.manPage)
		case !s.shipsNoManPage && !pkg.HasFile(s.manPage):
			t.Errorf("missing man page %q", s.manPage)
		}

		if s.dropIn != "" {
			if !pkg.HasFile(s.dropIn) {
				t.Errorf("missing drop-in %s", s.dropIn)
			}
			// dpkg keeps a conffile through remove, so a drop-in marked as
			// configuration outlives the agent it names, and the injector
			// logs an error in every process until a purge.
			if slices.Contains(pkg.ConfigFiles, s.dropIn) {
				t.Errorf("%s is marked as configuration, so removing the package "+
					"leaves it on disk (config files: %v)", s.dropIn, pkg.ConfigFiles)
			}
		}

		for _, configFile := range s.configFiles {
			if !pkg.HasFile(configFile) {
				t.Errorf("missing %s", configFile)
			}
			// An operator edits this file, and a conffile keeps the edit
			// through upgrades.
			if !slices.Contains(pkg.ConfigFiles, configFile) {
				t.Errorf("%s is installed but not marked as configuration (config files: %v)",
					configFile, pkg.ConfigFiles)
			}
		}

		for _, plainFile := range s.plainFiles {
			if !pkg.HasFile(plainFile) {
				t.Errorf("missing %s", plainFile)
			}
			// The same rule as for the drop-in: dpkg leaves an edited
			// conffile on disk through apt-get remove, which for a repository
			// definition means a sources entry outliving the certificate it
			// names.
			if slices.Contains(pkg.ConfigFiles, plainFile) {
				t.Errorf("%s is marked as configuration, so removing the package "+
					"can leave it on disk (config files: %v)", plainFile, pkg.ConfigFiles)
			}
		}

		// Everything a package owns lives under paths it is allowed to own,
		// which is what makes displacing the upstream package legal.
		allowed := []string{"/usr/lib/opentelemetry/", "/etc/opentelemetry/",
			"/usr/share/man/", "/usr/share/doc/", "/usr/share/licenses/" + s.name + "/"}
		if len(s.ownedPathPrefixes) > 0 {
			allowed = s.ownedPathPrefixes
		}
		for _, f := range pkg.Files {
			if !slices.ContainsFunc(allowed, func(p string) bool { return strings.HasPrefix(f, p) }) {
				t.Errorf("%s is outside the paths this package may own", f)
			}
		}
	})
}

// TestFormatsAgree checks that the same component and architecture installs
// exactly the same files whichever format carries it, apart from the license
// files each format puts where its own policy expects them (debOnly and
// rpmOnly). The two formats are produced from one staging tree, so any other
// difference means a format-specific rule dropped or added something.
func TestFormatsAgree(t *testing.T) {
	index := load(t)

	for _, s := range specs {
		arches := architectures
		if s.noarch {
			arches = []string{""}
		}
		for _, arch := range arches {
			deb, okDeb := index[key(s.name, "deb", s.wantArch("deb", arch))]
			rpm, okRPM := index[key(s.name, "rpm", s.wantArch("rpm", arch))]
			if !okDeb || !okRPM {
				continue // already reported by the per-package tests
			}

			t.Run(s.component+"/"+arch, func(t *testing.T) {
				debOnly, rpmOnly := debOnly(s.name), rpmOnly(s.name)
				debFiles := slices.DeleteFunc(slices.Clone(deb.Files), func(f string) bool {
					return slices.Contains(debOnly, f)
				})
				rpmFiles := slices.DeleteFunc(slices.Clone(rpm.Files), func(f string) bool {
					return slices.Contains(rpmOnly, f)
				})
				sort.Strings(debFiles)
				sort.Strings(rpmFiles)

				for _, missing := range difference(debFiles, rpmFiles) {
					t.Errorf("in the deb but not the rpm: %s", missing)
				}
				for _, missing := range difference(rpmFiles, debFiles) {
					t.Errorf("in the rpm but not the deb: %s", missing)
				}

				for _, f := range debFiles {
					debMode, inDeb := deb.Modes[f]
					rpmMode, inRPM := rpm.Modes[f]
					if inDeb != inRPM {
						t.Errorf("%s is a symlink in one format and a regular file in the other", f)
						continue
					}
					if inDeb && debMode != rpmMode {
						t.Errorf("%s is %04o in the deb and %04o in the rpm", f, debMode, rpmMode)
					}
				}

				if deb.FullVersion() != rpm.FullVersion() {
					t.Errorf("deb is %s but rpm is %s", deb.FullVersion(), rpm.FullVersion())
				}
			})
		}
	}
}

// debOnly and rpmOnly are the license files each format puts where its own
// policy expects them, and so the only files allowed in one format alone.
func debOnly(name string) []string {
	return []string{"/usr/share/doc/" + name + "/copyright"}
}

func rpmOnly(name string) []string {
	return []string{"/usr/share/licenses/" + name + "/LICENSE", "/usr/share/licenses/" + name + "/NOTICE"}
}

// TestShipsLicense checks that every package carries its license text: a
// copyright file in a deb, which Debian policy requires, and %license files in
// an rpm, which Fedora's guidelines require and which rpm installs even with
// --nodocs. Each must match the repository's sources byte for byte, so an
// empty, stale or unreadable file fails.
func TestShipsLicense(t *testing.T) {
	root := filepath.Join("..", "..")
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		if pkg.Format == "deb" {
			copyright := debOnly(s.name)[0]
			assertWorldReadable(t, pkg, copyright)
			content, err := pkginspect.ReadDebFile(pkg.Path, copyright)
			if err != nil {
				t.Fatal(err)
			}
			// The shared statement, this package's paragraph about what it
			// bundles, and NOTICE, which minimized images would drop from the doc
			// directory if it were a file of its own.
			for _, src := range []string{
				filepath.Join(root, "packaging", "common", "copyright"),
				filepath.Join(root, "packaging", "common", s.component, "copyright"),
				filepath.Join(root, "NOTICE"),
			} {
				want, err := os.ReadFile(src)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Contains(content, want) {
					t.Errorf("%s does not contain %s", copyright, src)
				}
			}
			return
		}

		want := rpmOnly(s.name)
		got := slices.Sorted(slices.Values(pkg.LicenseFiles))
		if !slices.Equal(got, want) {
			t.Errorf("%%license files are %v, want %v", got, want)
		}
		for _, f := range want {
			assertWorldReadable(t, pkg, f)
			src := filepath.Join(root, path.Base(f))
			if got, want := pkg.SHA256[f], fileSHA256(t, src); got != want {
				t.Errorf("%s has SHA-256 %q, want %q, the digest of %s", f, got, want, src)
			}
		}
	})
}

// assertWorldReadable checks that f is installed with mode 0644, as license
// text has to be readable by anyone on the host.
func assertWorldReadable(t *testing.T, pkg *pkginspect.Package, f string) {
	t.Helper()
	if mode, ok := pkg.Modes[f]; !ok {
		t.Errorf("missing %s", f)
	} else if mode != 0o644 {
		t.Errorf("%s is %04o, want 0644", f, mode)
	}
}

func fileSHA256(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// distributionDirs are provided by the base system of every supported rpm
// distribution: the filesystem package, or the release and key packages that
// own the repository and key directories. /usr/share/man/man8 is not among
// them: Amazon Linux 2023's filesystem package does not own it.
//
// internal/components keeps its own copy of this list; change both together.
var distributionDirs = []string{
	"/", "/etc", "/etc/pki", "/etc/pki/rpm-gpg", "/etc/yum.repos.d",
	"/usr", "/usr/lib", "/usr/share", "/usr/share/doc", "/usr/share/licenses",
	"/usr/share/man",
}

// TestRPMOwnsItsDirectories checks that an rpm owns every directory it
// creates. rpm removes only the directories a package lists, so one it creates
// without listing stays on disk after dnf remove, owned by nothing. A deb
// needs no such check: dpkg owns every parent of every file it unpacks.
func TestRPMOwnsItsDirectories(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		if pkg.Format != "rpm" {
			return
		}
		var unowned []string
		for _, entry := range slices.Concat(pkg.Files, slices.Collect(maps.Keys(pkg.DirModes))) {
			// Only an absolute path walks up to /, where the loop below ends.
			if !path.IsAbs(entry) {
				t.Errorf("%s is not an absolute path", entry)
				continue
			}
			for dir := path.Dir(entry); !slices.Contains(distributionDirs, dir); dir = path.Dir(dir) {
				if _, owned := pkg.DirModes[dir]; !owned && !slices.Contains(unowned, dir) {
					unowned = append(unowned, dir)
				}
			}
		}
		sort.Strings(unowned)
		for _, dir := range unowned {
			t.Errorf("creates %s without owning it, so dnf remove leaves it behind", dir)
		}
	})
}

// ownedDirs are the only directories a Dash0 rpm may own besides its doc and
// license directories: the OpenTelemetry trees, the man8 directory the man
// pages go in, and the apt directories the keyring ships into. A directory
// outside them belongs to the distribution or another package; claiming it
// needs a deliberate entry here.
var ownedDirs = []*regexp.Regexp{
	regexp.MustCompile(`^/etc/opentelemetry(/.*)?$`),
	regexp.MustCompile(`^/usr/lib/opentelemetry(/.*)?$`),
	regexp.MustCompile(`^/usr/share/man/man8$`),
	regexp.MustCompile(`^/etc/apt(/sources\.list\.d)?$`),
	regexp.MustCompile(`^/usr/share/keyrings$`),
}

// TestRPMOwnsOnlyItsDirectories checks that an rpm owns no directory outside
// ownedDirs and its own doc and license directories, so the parents the build
// declares never reach into a directory the distribution or another package
// provides.
//
// This is a tripwire test: if you have an excellent reason for files to appear
// outside the expected folders, then you should update the expected folders.
func TestRPMOwnsOnlyItsDirectories(t *testing.T) {
	eachPackage(t, func(t *testing.T, s spec, pkg *pkginspect.Package) {
		if pkg.Format != "rpm" {
			return
		}
		for _, dir := range slices.Sorted(maps.Keys(pkg.DirModes)) {
			if dir == "/usr/share/doc/"+pkg.Name || dir == "/usr/share/licenses/"+pkg.Name ||
				slices.ContainsFunc(ownedDirs, func(re *regexp.Regexp) bool { return re.MatchString(dir) }) {
				continue
			}
			t.Errorf("owns %s, which belongs to the distribution or another package", dir)
		}
	})
}

func difference(a, b []string) []string {
	inB := make(map[string]bool, len(b))
	for _, s := range b {
		inB[s] = true
	}
	var out []string
	for _, s := range a {
		if !inB[s] {
			out = append(out, s)
		}
	}
	return out
}

// placeholder matches the build-time substitution markers. Any that survive
// into a package mean a template was staged without being expanded, which
// produces a file that is syntactically fine and semantically wrong.
var placeholder = regexp.MustCompile(`@[A-Z][A-Z0-9_]*@`)

// dash0ImplementationVersion matches the jar manifest header the Dash0 Java
// distribution stamps, which reads dash0-<distro version>-otel-<agent version>.
var dash0ImplementationVersion = regexp.MustCompile(`(?m)^Implementation-Version: dash0-`)

// TestPayloadContents asserts what is inside installed files, which needs the
// payload and therefore reads the deb. Both formats are built from one staging
// tree and TestFormatsAgree checks they carry the same paths, so asserting
// content once covers both.
func TestPayloadContents(t *testing.T) {
	index := load(t)

	for _, s := range specs {
		arch := "amd64"
		if s.noarch {
			arch = ""
		}
		pkg, ok := index[key(s.name, "deb", s.wantArch("deb", arch))]
		if !ok {
			continue
		}

		t.Run(s.component, func(t *testing.T) {
			deb, err := pkginspect.OpenDeb(pkg.Path)
			if err != nil {
				t.Fatal(err)
			}

			version, release := readPins(t, s.component)
			wantVersion := version + "-" + release

			for _, entry := range s.requiredFiles {
				if !strings.HasSuffix(entry, ".js") && !strings.HasSuffix(entry, ".py") &&
					!strings.HasSuffix(entry, ".rb") && !strings.HasSuffix(entry, ".properties") {
					continue
				}
				content, err := deb.ReadFile(entry)
				if err != nil {
					continue // already reported by TestLayout
				}
				if match := placeholder.Find(content); match != nil {
					t.Errorf("%s still contains the unexpanded placeholder %s", entry, match)
				}
			}

			// The entry point reports which package instrumented a process, so
			// telemetry can be correlated with a package upgrade. Wrong values
			// here are invisible until someone reads a dashboard.
			for _, entry := range []string{
				"/usr/lib/opentelemetry/java/dash0-resource-attributes.properties",
				"/usr/lib/opentelemetry/nodejs/register.js",
				"/usr/lib/opentelemetry/python/glibc/sitecustomize.py",
				"/usr/lib/opentelemetry/ruby/glibc/opentelemetry-auto-instrumentation.rb",
			} {
				content, err := deb.ReadFile(entry)
				if err != nil {
					continue
				}
				for _, want := range []string{
					"dash0.package.name=" + s.name,
					"dash0.package.version=" + wantVersion,
				} {
					if !bytes.Contains(content, []byte(want)) {
						t.Errorf("%s does not set %s", entry, want)
					}
				}
			}

			assertPropagators(t, deb, pkg)

			switch s.component {
			case "dotnet":
				assertDotnetPayload(t, deb, pkg)
			case "java":
				assertJavaPayload(t, deb, pkg)
			case "nodejs":
				assertPruned(t, pkg)
			case "python":
				assertPythonPayload(t, deb, pkg)
			case "ruby":
				assertRubyPayload(t, deb, pkg)
			}

			assertNoBuildHostPaths(t, deb, pkg)
		})
	}
}

// wantPropagators is the composite every shipped otel-config.yaml declares, in
// order. It is the distributions' default when OTEL_PROPAGATORS is unset, and
// a configuration file replaces that default with whatever it names. The order
// matters: the composite extracts in order and the last valid context wins, so
// xray last is what makes an X-Ray context win over traceparent.
var wantPropagators = []string{"tracecontext", "baggage", "xray"}

// xrayPropagatorPrefixes is where each payload carries the code the name xray
// resolves to under declarative configuration. A file naming a propagator its
// SDK cannot find either fails to load or drops the name with a warning.
var xrayPropagatorPrefixes = map[string]string{
	"dotnet": "/usr/lib/opentelemetry/dotnet/glibc/net/net6.0/OpenTelemetry.Extensions.AWS.dll",
	"nodejs": "/usr/lib/opentelemetry/nodejs/node_modules/@opentelemetry/propagator-aws-xray/",
	"python": pythonPayloadRoot + "/opentelemetry/propagators/aws/",
	"ruby":   "/usr/lib/opentelemetry/ruby/glibc/gems/opentelemetry-propagator-xray-",
}

// assertPropagators checks the propagator block of every otel-config.yaml the
// package ships, and that the payload carries the X-Ray propagator it names.
func assertPropagators(t *testing.T, deb *pkginspect.DebContents, pkg *pkginspect.Package) {
	t.Helper()

	for _, f := range pkg.Files {
		if !strings.HasSuffix(f, "/otel-config.yaml") {
			continue
		}
		content, err := deb.ReadFile(f)
		if err != nil {
			t.Errorf("cannot read %s: %v", f, err)
			continue
		}
		var config struct {
			Propagator struct {
				Composite []map[string]any `yaml:"composite"`
			} `yaml:"propagator"`
		}
		if err := yaml.Unmarshal(content, &config); err != nil {
			t.Errorf("%s is not valid YAML: %v", f, err)
			continue
		}
		var names []string
		for _, entry := range config.Propagator.Composite {
			for name := range entry {
				names = append(names, name)
			}
			if len(entry) != 1 {
				t.Errorf("%s: a propagator.composite entry names %d propagators, "+
					"so their order is undefined", f, len(entry))
			}
		}
		if !slices.Equal(names, wantPropagators) {
			t.Errorf("%s declares the propagators %v, want %v in that order: a "+
				"composite extracts in order and the last propagator that finds a "+
				"valid context wins, so xray has to come last",
				f, names, wantPropagators)
		}

		if path.Base(path.Dir(f)) == "java" {
			assertJavaResolves(t, deb, names)
			continue
		}

		prefix, ok := xrayPropagatorPrefixes[path.Base(path.Dir(f))]
		if !ok {
			t.Errorf("%s: no known location for the X-Ray propagator in this payload", f)
			continue
		}
		if !slices.ContainsFunc(pkg.Files, func(p string) bool { return strings.HasPrefix(p, prefix) }) {
			t.Errorf("%s names xray, but the payload has nothing under %s, so the "+
				"SDK cannot resolve it", f, prefix)
		}
	}
}

// dotnetMinimumMajorVersion is the oldest .NET major version the drop-in must
// tell the injector to instrument.
//
// It is restated here rather than read from the drop-in the package ships,
// which is the point of this suite: the injector's own default is 8, so a
// drop-in that loses this line leaves every .NET 6 and .NET 7 process on the
// host uninstrumented, with nothing but an info-level log line to say so. No
// install test and no single-version end-to-end run would notice.
const dotnetMinimumMajorVersion = "dotnet_auto_instrumentation_minimum_dotnet_major_version=6"

// assertDotnetPayload checks the parts of the .NET package the injector
// resolves against: the drop-in's settings, and the native profiler.
func assertDotnetPayload(t *testing.T, deb *pkginspect.DebContents, pkg *pkginspect.Package) {
	t.Helper()

	dropIn, err := deb.ReadFile("/etc/opentelemetry/injector/conf.d/dotnet.conf")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(dropIn, []byte(dotnetMinimumMajorVersion)) {
		t.Errorf("the drop-in does not set %q, so the injector falls back to its "+
			"default of 8 and skips .NET 6 and 7 processes:\n%s", dotnetMinimumMajorVersion, dropIn)
	}

	// The tree is bundled per architecture precisely because of this one
	// file. Shipping the wrong architecture's profiler produces a package that
	// installs and then makes every .NET process on the host fail to start.
	profiler := "/usr/lib/opentelemetry/dotnet/glibc/linux-" +
		map[string]string{"amd64": "x64", "arm64": "arm64"}[pkg.Arch] +
		"/OpenTelemetry.AutoInstrumentation.Native.so"
	if !pkg.HasFile(profiler) {
		t.Fatalf("missing the native profiler at %s", profiler)
	}
	assertELFArch(t, deb, profiler, pkg.Arch)
}

// javaAgentJar is the path of the agent jar, which is the whole Java payload.
const javaAgentJar = "/usr/lib/opentelemetry/java/opentelemetry-javaagent.jar"

// javaComponentProviders is the service file inside javaAgentJar naming every
// ComponentProvider a declaratively configured SDK can resolve a name against.
const javaComponentProviders = "inst/META-INF/services/" +
	"io.opentelemetry.sdk.autoconfigure.spi.internal.ComponentProvider"

// javaProviderClasses maps every propagator and detector name the shipped Java
// otel-config.yaml uses to the class javaComponentProviders must list for it.
// An empty value means the SDK builds the name in and needs no provider.
var javaProviderClasses = map[string]string{
	"tracecontext": "",
	"baggage":      "",
	"xray": "io.opentelemetry.javaagent.shaded." +
		"io.opentelemetry.contrib.awsxray.propagator.internal.AwsXrayComponentProvider",
	"host": "io.opentelemetry.javaagent.shaded." +
		"instrumentation.resources.internal.HostResourceComponentProvider",
	"process": "io.opentelemetry.javaagent.shaded." +
		"instrumentation.resources.internal.ProcessResourceComponentProvider",
	"container": "io.opentelemetry.javaagent.shaded." +
		"instrumentation.resources.internal.ContainerResourceComponentProvider",
	"jar": "io.opentelemetry.javaagent.shaded." +
		"instrumentation.resources.internal.JarResourceComponentProvider",
	"manifest": "io.opentelemetry.javaagent.shaded." +
		"instrumentation.resources.internal.ManifestResourceComponentProvider",
	"spring":  "io.opentelemetry.instrumentation.spring.resources.SpringResourceComponentProvider",
	"service": "io.opentelemetry.sdk.autoconfigure.declarativeconfig.ServiceResourceDetector",
	"thread_details": "io.opentelemetry.javaagent.shaded." +
		"instrumentation.thread.internal.ThreadDetailsComponentProvider",
	"batch": "",
}

func assertJavaPayload(t *testing.T, deb *pkginspect.DebContents, _ *pkginspect.Package) {
	t.Helper()

	archive, ok := openJavaAgentJar(t, deb)
	if !ok {
		return
	}

	manifest, err := archive.Open("META-INF/MANIFEST.MF")
	if err != nil {
		t.Fatalf("%s has no manifest: %v", javaAgentJar, err)
	}
	defer manifest.Close()
	declared, err := io.ReadAll(manifest)
	if err != nil {
		t.Fatal(err)
	}

	if !dash0ImplementationVersion.Match(declared) {
		t.Errorf("the manifest of %s declares no Dash0 Implementation-Version, so "+
			"this is not the Dash0 agent; it reads:\n%s", javaAgentJar, declared)
	}

	assertJavaConfig(t, deb)
}

// javaConfigPath is where the Java package installs its declarative
// configuration file.
const javaConfigPath = "/etc/opentelemetry/java/otel-config.yaml"

// wantJavaDetectors is the detector list the shipped Java otel-config.yaml
// declares, in order.
var wantJavaDetectors = []string{
	"host", "process", "jar", "manifest", "spring", "service", "container",
}

// wantJavaSampler is the sampler the shipped Java otel-config.yaml declares.
const wantJavaSampler = "always_on"

// wantJavaSpanProcessors is the span processor list the shipped Java
// otel-config.yaml declares, in order.
var wantJavaSpanProcessors = []string{"thread_details", "batch"}

// javaMillisecondReference matches an interpolation whose default is a bare
// number of milliseconds, which is the only form the schema's integer-typed
// duration fields accept.
var javaMillisecondReference = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_.]*:-[0-9]+}$`)

// javaOTLPEndpoint is the endpoint every exporter in the shipped Java
// otel-config.yaml declares, with the signal path left to the caller.
const javaOTLPEndpoint = "${OTEL_EXPORTER_OTLP_ENDPOINT:-http://localhost:4318}/v1/"

// wantJavaAttributesList is the resource.attributes_list the shipped Java
// otel-config.yaml declares.
const wantJavaAttributesList = "${OTEL_RESOURCE_ATTRIBUTES:-}"

// wantJavaHeadersList is the headers_list every exporter in the shipped Java
// otel-config.yaml declares.
const wantJavaHeadersList = "${OTEL_EXPORTER_OTLP_HEADERS:-}"

// wantJavaCompression is the compression every exporter in the shipped Java
// otel-config.yaml declares.
const wantJavaCompression = "${OTEL_EXPORTER_OTLP_COMPRESSION:-none}"

// javaOTLPExporter is one signal's exporter node in the shipped Java
// otel-config.yaml.
type javaOTLPExporter struct {
	OTLPHTTP struct {
		Endpoint    string `yaml:"endpoint"`
		HeadersList string `yaml:"headers_list"`
		Compression string `yaml:"compression"`
	} `yaml:"otlp_http"`
}

// assertJavaOTLPExporter requires one exporter of the shipped Java
// otel-config.yaml to interpolate the endpoint and the headers of the signal
// named by path.
func assertJavaOTLPExporter(t *testing.T, exporter javaOTLPExporter, path string) {
	t.Helper()

	if want := javaOTLPEndpoint + path; exporter.OTLPHTTP.Endpoint != want {
		t.Errorf("%s declares the %s endpoint as %q, want %q: the SDK reads no "+
			"OTEL_ variable under a configuration file, so this interpolation is "+
			"the only thing carrying OTEL_EXPORTER_OTLP_ENDPOINT into the JVM and "+
			"without it every host posts to localhost",
			javaConfigPath, path, exporter.OTLPHTTP.Endpoint, want)
	}
	if exporter.OTLPHTTP.HeadersList != wantJavaHeadersList {
		t.Errorf("%s declares the %s headers_list as %q, want %q: without it the "+
			"Dash0 authorization header never reaches the exporter and every "+
			"export is rejected", javaConfigPath, path,
			exporter.OTLPHTTP.HeadersList, wantJavaHeadersList)
	}
	if exporter.OTLPHTTP.Compression != wantJavaCompression {
		t.Errorf("%s declares the %s compression as %q, want %q: without it "+
			"OTEL_EXPORTER_OTLP_COMPRESSION stops applying, which the README "+
			"promises it does not", javaConfigPath, path,
			exporter.OTLPHTTP.Compression, wantJavaCompression)
	}
}

// assertJavaConfig requires the shipped Java otel-config.yaml to declare the
// detectors, the sampler, the metric durations and the exporter interpolations
// the README and the man page promise, and the agent jar to resolve every name
// it uses.
func assertJavaConfig(t *testing.T, deb *pkginspect.DebContents) {
	t.Helper()

	content, err := deb.ReadFile(javaConfigPath)
	if err != nil {
		return // already reported by TestLayout
	}

	var config struct {
		Resource struct {
			Detection struct {
				Detectors []map[string]any `yaml:"detectors"`
			} `yaml:"detection/development"`
			AttributesList string `yaml:"attributes_list"`
		} `yaml:"resource"`
		TracerProvider struct {
			Sampler    map[string]any         `yaml:"sampler"`
			Processors []map[string]yaml.Node `yaml:"processors"`
		} `yaml:"tracer_provider"`
		MeterProvider struct {
			Readers []struct {
				Periodic struct {
					Interval string           `yaml:"interval"`
					Timeout  string           `yaml:"timeout"`
					Exporter javaOTLPExporter `yaml:"exporter"`
				} `yaml:"periodic"`
			} `yaml:"readers"`
		} `yaml:"meter_provider"`
		LoggerProvider struct {
			Processors []struct {
				Batch struct {
					Exporter javaOTLPExporter `yaml:"exporter"`
				} `yaml:"batch"`
			} `yaml:"processors"`
		} `yaml:"logger_provider"`
	}
	if err := yaml.Unmarshal(content, &config); err != nil {
		t.Fatalf("%s is not valid YAML: %v", javaConfigPath, err)
	}

	var names []string
	for _, entry := range config.Resource.Detection.Detectors {
		if len(entry) != 1 {
			t.Errorf("%s: a detectors entry names %d detectors, so their order is "+
				"undefined", javaConfigPath, len(entry))
		}
		for name := range entry {
			names = append(names, name)
		}
	}
	if !slices.Equal(names, wantJavaDetectors) {
		t.Errorf("%s declares the detectors %v, want %v in that order: jar, "+
			"manifest, spring and container arrive only because they are named "+
			"here, and naming host, process and service keeps the file readable "+
			"on its own and keeps the three service-name detectors ahead of "+
			"service",
			javaConfigPath, names, wantJavaDetectors)
	}

	var resolvable []string
	for _, name := range names {
		if strings.HasPrefix(name, "dash0_") {
			t.Errorf("%s names the detector %q, and the Java distribution "+
				"registers no component provider under any dash0_ name: the "+
				"agent logs that it failed to start and the JVM then runs "+
				"uninstrumented and exits zero", javaConfigPath, name)
			continue
		}
		resolvable = append(resolvable, name)
	}

	var spanProcessors []string
	for _, entry := range config.TracerProvider.Processors {
		if len(entry) != 1 {
			t.Errorf("%s: a tracer_provider.processors entry names %d processors, "+
				"so their order is undefined", javaConfigPath, len(entry))
		}
		for name := range entry {
			spanProcessors = append(spanProcessors, name)
		}
	}
	if !slices.Equal(spanProcessors, wantJavaSpanProcessors) {
		t.Errorf("%s declares the span processors %v, want %v in that order: the "+
			"agent adds thread_details itself only on the environment path, so "+
			"without it every span loses thread.name and thread.id and nothing "+
			"is logged", javaConfigPath, spanProcessors, wantJavaSpanProcessors)
	}
	assertJavaResolves(t, deb, append(resolvable, spanProcessors...))

	if _, ok := config.TracerProvider.Sampler[wantJavaSampler]; !ok || len(config.TracerProvider.Sampler) != 1 {
		t.Errorf("%s declares the sampler %v, want only %q: it is what the "+
			"distribution defaults to, and naming it here keeps the file "+
			"readable on its own rather than resting on that default",
			javaConfigPath, slices.Sorted(maps.Keys(config.TracerProvider.Sampler)), wantJavaSampler)
	}

	if len(config.MeterProvider.Readers) != 1 {
		t.Fatalf("%s declares %d metric readers, want 1",
			javaConfigPath, len(config.MeterProvider.Readers))
	}
	durations := map[string]string{
		"interval": config.MeterProvider.Readers[0].Periodic.Interval,
		"timeout":  config.MeterProvider.Readers[0].Periodic.Timeout,
	}
	for _, field := range slices.Sorted(maps.Keys(durations)) {
		if !javaMillisecondReference.MatchString(durations[field]) {
			t.Errorf("%s declares meter_provider.readers[0].periodic.%s as %q, "+
				"want an interpolation defaulting to bare milliseconds: the schema "+
				"types the field as an integer, so a suffixed duration such as 30s "+
				"makes the agent reject the whole file and the JVM then runs "+
				"uninstrumented and exits zero", javaConfigPath, field, durations[field])
		}
	}

	if config.Resource.AttributesList != wantJavaAttributesList {
		t.Errorf("%s declares resource.attributes_list as %q, want %q: the SDK "+
			"reads no OTEL_ variable under a configuration file, so this "+
			"interpolation is the only thing carrying OTEL_RESOURCE_ATTRIBUTES "+
			"into the JVM", javaConfigPath, config.Resource.AttributesList,
			wantJavaAttributesList)
	}

	if len(config.LoggerProvider.Processors) != 1 {
		t.Fatalf("%s declares %d log record processors, want 1",
			javaConfigPath, len(config.LoggerProvider.Processors))
	}
	if !slices.Contains(spanProcessors, "batch") {
		t.Fatalf("%s declares no batch span processor", javaConfigPath)
	}
	var batch struct {
		Exporter javaOTLPExporter `yaml:"exporter"`
	}
	node, ok := config.TracerProvider.Processors[slices.Index(spanProcessors, "batch")]["batch"]
	if !ok {
		t.Fatalf("%s declares no batch span processor", javaConfigPath)
	}
	if err := node.Decode(&batch); err != nil {
		t.Fatalf("%s: the batch span processor does not parse: %v", javaConfigPath, err)
	}
	assertJavaOTLPExporter(t, batch.Exporter, "traces")
	assertJavaOTLPExporter(t, config.MeterProvider.Readers[0].Periodic.Exporter, "metrics")
	assertJavaOTLPExporter(t, config.LoggerProvider.Processors[0].Batch.Exporter, "logs")
}

// assertJavaResolves checks that javaAgentJar registers the component provider
// each of names resolves to.
func assertJavaResolves(t *testing.T, deb *pkginspect.DebContents, names []string) {
	t.Helper()

	archive, ok := openJavaAgentJar(t, deb)
	if !ok {
		return
	}

	services, err := archive.Open(javaComponentProviders)
	if err != nil {
		t.Fatalf("%s carries no %s, so the SDK resolves no declarative "+
			"configuration name at all: %v", javaAgentJar, javaComponentProviders, err)
	}
	defer services.Close()
	content, err := io.ReadAll(services)
	if err != nil {
		t.Fatal(err)
	}
	registered := strings.Fields(string(content))

	for _, name := range names {
		class, known := javaProviderClasses[name]
		if !known {
			t.Errorf("%s names %q and javaProviderClasses does not record which "+
				"class resolves it; a name nothing resolves stops the SDK from "+
				"building and leaves the JVM uninstrumented", javaConfigPath, name)
			continue
		}
		if class == "" {
			continue
		}
		if !slices.Contains(registered, class) {
			t.Errorf("%s names %q, and %s registers no %s, so the SDK cannot "+
				"resolve it; the jar registers:\n%s",
				javaConfigPath, name, javaAgentJar, class, content)
		}
	}
}

// openJavaAgentJar reads javaAgentJar out of the package, reporting false when
// the package does not carry it.
func openJavaAgentJar(t *testing.T, deb *pkginspect.DebContents) (*zip.Reader, bool) {
	t.Helper()

	content, err := deb.ReadFile(javaAgentJar)
	if err != nil {
		return nil, false
	}
	archive, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		t.Fatalf("%s is not a zip archive, so it is not a jar: %v", javaAgentJar, err)
	}
	return archive, true
}

// assertPruned guards the size reduction that keeps the Node.js package from
// installing a few hundred megabytes of files Node never reads.
func assertPruned(t *testing.T, pkg *pkginspect.Package) {
	t.Helper()
	for _, f := range pkg.Files {
		for _, suffix := range []string{".map", ".d.ts", ".d.mts", ".d.cts"} {
			if strings.HasSuffix(f, suffix) {
				t.Errorf("build-time file survived pruning: %s", f)
			}
		}
	}
}

func assertPythonPayload(t *testing.T, deb *pkginspect.DebContents, pkg *pkginspect.Package) {
	t.Helper()

	// pip writes console scripts whose shebang names the build host's
	// interpreter. They are removed at build time; if they come back, the
	// package ships files that only run on the machine that built it.
	for _, f := range pkg.Files {
		if strings.HasPrefix(f, "/usr/lib/opentelemetry/python/glibc/bin/") {
			t.Errorf("console script survived: %s", f)
		}
	}

	var objects []string
	for _, f := range pkg.Files {
		if strings.HasSuffix(f, ".so") {
			objects = append(objects, f)
		}
	}
	if len(objects) == 0 {
		t.Error("no shared object in the payload, so this is not the resolved closure")
	}
	for _, object := range objects {
		assertELFArch(t, deb, object, pkg.Arch)
		if strings.Contains(object, ".abi3.") {
			continue
		}
		importPackage := strings.TrimPrefix(object, pythonPayloadRoot+"/")
		if slash := strings.Index(importPackage, "/"); slash >= 0 {
			importPackage = importPackage[:slash]
		}
		if _, ok := pythonABIExceptions[importPackage]; !ok {
			t.Errorf(
				"%s is not a stable-ABI object and %q is not an ABI exception, "+
					"so the package works on one Python version only",
				object, importPackage)
		}
	}

	// The startup checks stand the distribution down when they cannot read
	// this file, so an empty one disables instrumentation everywhere.
	deps, err := deb.ReadFile("/usr/lib/opentelemetry/python/glibc/all-dependencies.txt")
	if err != nil {
		t.Fatal(err)
	}
	shipped, err := deb.ReadFile(
		"/usr/lib/opentelemetry/python/glibc/dash0/opentelemetry/injector/all-dependencies.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(deps, shipped) {
		t.Error("all-dependencies.txt is not the copy the distribution wheel ships")
	}

	lines := strings.Split(strings.TrimSpace(string(deps)), "\n")
	if len(lines) < 10 {
		t.Errorf("all-dependencies.txt lists only %d requirements", len(lines))
	}
	names := make([]string, len(lines))
	pins := 0
	for i, line := range lines {
		end := strings.IndexAny(line, "<>=!~; ")
		if end < 0 {
			end = len(line)
		}
		if end == 0 {
			t.Errorf("%q does not start with a package name", line)
			continue
		}
		names[i] = line[:end]
		if strings.Contains(line, "==") {
			pins++
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Error("all-dependencies.txt is not sorted by name, so a diff between two builds is unreadable")
	}
	if pins == len(lines) {
		t.Error("every line pins one version, so the manifest is not the one the wheel generates")
	}
}

func assertRubyPayload(t *testing.T, deb *pkginspect.DebContents, pkg *pkginspect.Package) {
	t.Helper()

	const gems = "/usr/lib/opentelemetry/ruby/glibc/gems/"

	// The entry file requires the distribution from a directory named at build
	// time; a mismatch is a package that loads nothing.
	entry, err := deb.ReadFile("/usr/lib/opentelemetry/ruby/glibc/opentelemetry-auto-instrumentation.rb")
	if err != nil {
		t.Fatal(err)
	}
	var distro string
	for _, f := range pkg.Files {
		if strings.HasPrefix(f, gems+"dash0-opentelemetry-") && strings.HasSuffix(f, "/lib/dash0-opentelemetry.rb") {
			distro = strings.Split(strings.TrimPrefix(f, gems), "/")[0]
		}
	}
	if distro == "" {
		t.Fatal("the distribution's entry point is missing from the gem tree")
	}
	if !bytes.Contains(entry, []byte("'"+distro+"'")) {
		t.Errorf("the entry file does not require the bundled %s", distro)
	}

	// Every compiled object must come from a glibc build of google-protobuf for
	// the target: a musl or generic variant fails to load on the hosts this
	// package installs on, and nothing may have been compiled at build time.
	machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64", "x86_64": "x86_64", "aarch64": "aarch64"}[pkg.Arch]
	var objects []string
	for _, f := range pkg.Files {
		if strings.HasSuffix(f, ".so") {
			objects = append(objects, f)
		}
	}
	if len(objects) == 0 {
		t.Error("no google-protobuf extension, so the OTLP exporters cannot load")
	}
	for _, object := range objects {
		if !strings.HasPrefix(object, gems+"google-protobuf-") || !strings.Contains(object, "-"+machine+"-linux-gnu/") {
			t.Errorf("%s is not from the glibc %s build of google-protobuf", object, machine)
		}
		assertELFArch(t, deb, object, pkg.Arch)
	}

	for _, f := range pkg.Files {
		if strings.HasPrefix(f, gems+"bigdecimal-") {
			t.Errorf("bigdecimal is bundled, but it is excluded: %s", f)
			break
		}
	}
}

// assertELFArch checks a compiled object was resolved for the target, not the
// build host. Cross-architecture builds are the whole reason the resolution is
// pinned, and getting it wrong produces a package that installs and then fails
// to import.
func assertELFArch(t *testing.T, deb *pkginspect.DebContents, path, arch string) {
	t.Helper()

	content, err := deb.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := elf.NewFile(bytes.NewReader(content))
	if err != nil {
		t.Fatalf("%s is not an ELF object: %v", path, err)
	}
	defer file.Close()

	want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch]
	if file.Machine != want {
		t.Errorf("%s is built for %s, but the package is %s", path, file.Machine, arch)
	}
	if file.Class != elf.ELFCLASS64 {
		t.Errorf("%s is not 64-bit", path)
	}
}

// assertNoBuildHostPaths is the reproducibility check: nothing the build
// generates may refer to the machine that produced it.
//
// Two different checks, because a blanket content scan does not work. Vendored
// third-party trees legitimately contain strings like "/Users/" in their own
// sources and readmes, so scanning everything reports the dependency tree
// rather than the build. What is actually ours is the generated files, and
// what actually breaks on another host is a shebang.
func assertNoBuildHostPaths(t *testing.T, deb *pkginspect.DebContents, pkg *pkginspect.Package) {
	t.Helper()

	// Absolute paths that exist only on a developer's machine or a runner's
	// workspace. Anything naming one of these is broken on every other host.
	leaks := []string{"/Users/", "/home/runner/", "/opt/homebrew/", "/private/var/folders/", "/private/tmp/"}

	for _, f := range pkg.Files {
		content, err := deb.ReadFile(f)
		if err != nil || len(content) > 1<<20 || !isProbablyText(content) {
			continue
		}

		// An interpreter path that does not exist on the target makes the file
		// unrunnable, wherever the file came from.
		if shebang, _, _ := bytes.Cut(content, []byte("\n")); bytes.HasPrefix(shebang, []byte("#!")) {
			for _, leak := range leaks {
				if bytes.Contains(shebang, []byte(leak)) {
					t.Errorf("%s has a build-host shebang: %s", f, shebang)
					break
				}
			}
		}

		if !isGenerated(f) {
			continue
		}
		for _, leak := range leaks {
			if bytes.Contains(content, []byte(leak)) {
				t.Errorf("%s is generated by the build and refers to a build-host path (%s)", f, leak)
				break
			}
		}
	}
}

// isGenerated reports whether the build produced a file, as opposed to
// unpacking it from a distribution.
func isGenerated(path string) bool {
	generated := []string{
		"/usr/lib/opentelemetry/java/dash0-resource-attributes.properties",
		"/usr/lib/opentelemetry/nodejs/register.js",
		"/usr/lib/opentelemetry/python/glibc/sitecustomize.py",
		"/usr/lib/opentelemetry/python/glibc/all-dependencies.txt",
		"/usr/lib/opentelemetry/ruby/glibc/opentelemetry-auto-instrumentation.rb",
	}
	return slices.Contains(generated, path) ||
		strings.HasPrefix(path, "/etc/opentelemetry/") ||
		strings.HasPrefix(path, "/usr/share/doc/")
}

// isProbablyText avoids scanning compiled objects, which legitimately contain
// byte sequences resembling paths.
func isProbablyText(content []byte) bool {
	if len(content) > 4 && bytes.Equal(content[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return false
	}
	return !bytes.Contains(content, []byte{0})
}

// readPins reads a component's version pins itself, rather than through the
// code that chose the version of the package, so the two can disagree and be
// caught. Only the parsing of each file is shared with the build.
func readPins(t *testing.T, component string) (version, release string) {
	t.Helper()

	dir := filepath.Join("..", "..", "packaging", "common", component)
	version = pinnedValue(t, filepath.Join(dir, "release.txt"))
	if version == "" {
		// A component built from source pins a version tag instead, and that
		// tag is the only version pin it is allowed to have.
		ref := pinnedValue(t, filepath.Join(dir, "git-ref.txt"))
		version = strings.TrimPrefix(strings.TrimPrefix(ref, "refs/tags/"), "v")
	}
	version = strings.TrimPrefix(version, "v")
	release = pinnedValue(t, filepath.Join(dir, "revision.txt"))

	if version == "" || release == "" {
		t.Fatalf("%s: cannot read version pins", component)
	}
	return version, release
}

// pinnedValue returns the version a pin file pins, or "" when the file does not
// exist. It shares the build's parser, so a pin the build refuses fails here
// too, but not the build's choice between release.txt and git-ref.txt.
func pinnedValue(t *testing.T, path string) string {
	t.Helper()

	pin, err := fetch.ReadReleasePin(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return pin.Version
}
