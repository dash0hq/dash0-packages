// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"slices"
	"testing"
)

// TestMetapackageRecommendsEveryLanguage checks that dash0-opentelemetry
// recommends every package that stands in for an upstream language agent, so
// adding a language without adding it here fails.
func TestMetapackageRecommendsEveryLanguage(t *testing.T) {
	var languages []string
	for _, comp := range All {
		if slices.Contains(comp.Relations.Suggests, "opentelemetry-injector1") {
			languages = append(languages, comp.PackageName)
		}
	}
	if len(languages) == 0 {
		t.Fatal("found no language packages in All")
	}

	got := slices.Sorted(slices.Values(Metapackage.Relations.Recommends))
	want := slices.Sorted(slices.Values(languages))
	if !slices.Equal(got, want) {
		t.Errorf("Recommends = %v, want every language package %v", got, want)
	}
}

// TestMetapackageDependsOnTheInjector checks the one hard dependency besides
// the keyring: without the injector no language package instruments anything.
func TestMetapackageDependsOnTheInjector(t *testing.T) {
	if !slices.Contains(Metapackage.Relations.Depends, injectorPackageName) {
		t.Errorf("Depends = %v, missing %q", Metapackage.Relations.Depends, injectorPackageName)
	}
	for _, rec := range Metapackage.Relations.Recommends {
		if slices.Contains(Metapackage.Relations.Depends, rec) {
			t.Errorf("%s is both a Depends and a Recommends", rec)
		}
	}
}
