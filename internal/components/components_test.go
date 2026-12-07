// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"slices"
	"strings"
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

// displacedBy names the upstream package each of our packages stands in for.
// It is written out rather than derived from the component name so that adding
// a component forces a deliberate choice here — the relation is the contract,
// and a silently derived one is a contract nobody reviewed.
var displacedBy = map[string]struct {
	concrete        string
	replacesNothing bool
	suggestsAgent   bool
}{
	"injector": {concrete: "opentelemetry-injector"},
	"dotnet":   {concrete: "opentelemetry-dotnet-autoinstrumentation", suggestsAgent: true},
	"java":     {concrete: "opentelemetry-java-autoinstrumentation", suggestsAgent: true},
	"nodejs":   {concrete: "opentelemetry-nodejs-autoinstrumentation", suggestsAgent: true},
	"python":   {concrete: "opentelemetry-python-autoinstrumentation", suggestsAgent: true},
	"ruby":     {concrete: "opentelemetry-ruby-autoinstrumentation", suggestsAgent: true},
	"keyring":  {replacesNothing: true},
	// dash0-opentelemetry pulls packages in rather than standing in for one.
	"opentelemetry": {replacesNothing: true},
}

// TestVendorContract asserts the rules from upstream's
// docs/design/packages-meta-architecture.md that make a package a legal
// replacement for an upstream one. Getting any of these wrong produces a
// package that installs but does not participate in the interface, which is
// not something an install test would notice.
func TestVendorContract(t *testing.T) {
	for _, comp := range All {
		t.Run(comp.Name, func(t *testing.T) {
			want, ok := displacedBy[comp.Name]
			if !ok {
				t.Fatalf("component %q has no entry in displacedBy; declare what it replaces", comp.Name)
			}
			concrete := want.concrete
			switch {
			case want.replacesNothing && concrete != "":
				t.Fatalf("declares both the concrete package %q and replacesNothing; "+
					"it cannot be both", concrete)
			case !want.replacesNothing && concrete == "":
				t.Fatalf("has an empty entry in displacedBy; name the concrete package " +
					"it replaces, or set replacesNothing to say it replaces none")
			}

			if !strings.HasPrefix(comp.PackageName, "dash0-") {
				t.Errorf("package name %q does not carry the dash0- prefix; a "+
					"replacement must have a distinct concrete name", comp.PackageName)
			}

			if want.replacesNothing {
				relations := len(comp.Relations.Provides) +
					len(comp.Relations.Conflicts) + len(comp.Relations.Replaces)
				if relations != 0 {
					t.Errorf("declared as replacing no upstream package, but carries "+
						"%d vendor relations", relations)
				}
			} else {
				// The suffix is the interface generation, not a version: it must be
				// present, or nothing that depends on the interface resolves here.
				if !slices.Contains(comp.Relations.Provides, concrete+"1") {
					t.Errorf("Provides = %v, missing virtual name %q",
						comp.Relations.Provides, concrete+"1")
				}

				// Conflicts and Replaces must name the concrete package, never the
				// virtual one: conflicting with the interface would make this package
				// uninstallable alongside itself.
				for name, rel := range map[string][]string{
					"Conflicts": comp.Relations.Conflicts,
					"Replaces":  comp.Relations.Replaces,
				} {
					if !slices.Contains(rel, concrete) {
						t.Errorf("%s = %v, missing %q", name, rel, concrete)
					}
					if slices.Contains(rel, concrete+"1") {
						t.Errorf("%s = %v names the virtual package; it must name the "+
							"concrete one", name, rel)
					}
				}
			}

			// Depending on the injector would make the agent uninstallable
			// without it, which is not how upstream's graph is shaped.
			if slices.Contains(comp.Relations.Depends, "opentelemetry-injector1") {
				t.Error("Depends on the injector; upstream only Suggests it")
			}
			switch suggests := slices.Contains(comp.Relations.Suggests, "opentelemetry-injector1"); {
			case want.suggestsAgent && !suggests:
				t.Errorf("Suggests = %v, missing opentelemetry-injector1",
					comp.Relations.Suggests)
			case !want.suggestsAgent && suggests:
				// The injector package itself must not suggest its own
				// interface, which would be a self-reference.
				t.Errorf("Suggests = %v, but this package provides that interface",
					comp.Relations.Suggests)
			}

			if comp.ContentsFunc == nil {
				t.Error("ContentsFunc is nil; the package would ship no payload")
			}
			if comp.Description == "" {
				t.Error("Description is empty")
			}
		})
	}
}

// TestEveryPackageDependsOnTheKeyring asserts that installing any Dash0
// package also installs the one that owns the signing certificate. Bootstrap
// writes that certificate by hand, and nothing upgrades a file no package
// owns, so without this dependency a rotation reaches only the hosts that
// happened to install dash0-keyring by name.
func TestEveryPackageDependsOnTheKeyring(t *testing.T) {
	for _, comp := range All {
		t.Run(comp.Name, func(t *testing.T) {
			depends := slices.Contains(comp.Relations.Depends, keyringPackageName)

			if comp.PackageName == keyringPackageName {
				if depends {
					t.Errorf("Depends = %v, which names the package itself",
						comp.Relations.Depends)
				}
				return
			}

			if !depends {
				t.Errorf("Depends = %v, missing %q", comp.Relations.Depends, keyringPackageName)
			}
		})
	}
}

func TestNamesAreUniqueAndResolvable(t *testing.T) {
	seenName := map[string]bool{}
	seenPackage := map[string]bool{}

	for _, comp := range All {
		if seenName[comp.Name] {
			t.Errorf("duplicate component name %q", comp.Name)
		}
		if seenPackage[comp.PackageName] {
			t.Errorf("duplicate package name %q", comp.PackageName)
		}
		seenName[comp.Name] = true
		seenPackage[comp.PackageName] = true

		got, ok := ByName(comp.Name)
		if !ok {
			t.Errorf("ByName(%q) not found", comp.Name)
			continue
		}
		if got.PackageName != comp.PackageName {
			t.Errorf("ByName(%q) returned %q", comp.Name, got.PackageName)
		}
	}

	if _, ok := ByName("no-such-component"); ok {
		t.Error("ByName returned a component for an unknown name")
	}

	if len(Names()) != len(All) {
		t.Errorf("Names() has %d entries, want %d", len(Names()), len(All))
	}
}

func TestApplyIdentity(t *testing.T) {
	in := builder.Config{
		Version:      "1.2.3",
		Arch:         "arm64",
		PackagingDir: "/pkg",
		OutputDir:    "/out",
	}

	got := ApplyIdentity(in)

	if got.Vendor != vendor || got.Maintainer != maintainer ||
		got.License != license || got.Homepage != homepage {
		t.Errorf("identity not applied: %+v", got)
	}

	// The identity fields are the only thing this touches; the build parameters
	// belong to the caller.
	in.Vendor, in.Maintainer, in.License, in.Homepage = got.Vendor, got.Maintainer, got.License, got.Homepage
	if got != in {
		t.Errorf("ApplyIdentity changed build parameters:\n got %+v\nwant %+v", got, in)
	}
}
