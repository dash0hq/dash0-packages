// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package features

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSpliceReplacesOnlyTheSection(t *testing.T) {
	readme := "# Title\n\n## Before\n\ntext\n\n## Features by language\n\nold\n\n### Sub\n\n```sh\n## not a heading\n```\n\n## After\n\nkept\n"
	got, err := Splice(readme, "## Features by language\n\nnew\n\n")
	if err != nil {
		t.Fatal(err)
	}
	want := "# Title\n\n## Before\n\ntext\n\n## Features by language\n\nnew\n\n## After\n\nkept\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestSpliceAtTheEndOfTheFile(t *testing.T) {
	got, err := Splice("# Title\n\n## Features by language\n\nold\n", "## Features by language\n\nnew\n\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Title\n\n## Features by language\n\nnew\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSpliceWithoutTheSection(t *testing.T) {
	if _, err := Splice("# Title\n", "x"); err == nil {
		t.Error("expected an error for a README without the section")
	}
}

func TestHasConfigEntry(t *testing.T) {
	config := []byte(`
propagator:
  composite:
    - tracecontext: {}
    - xray: {}
tracer_provider:
  sampler:
    always_on: {}
meter_provider:
  readers:
    - periodic:
        interval: 1000
`)
	cases := []struct {
		entry ConfigEntry
		want  bool
	}{
		{ConfigEntry{"propagator.composite", "xray"}, true},
		{ConfigEntry{"propagator.composite", "b3"}, false},
		{ConfigEntry{"tracer_provider.sampler", "always_on"}, true},
		{ConfigEntry{"tracer_provider.sampler", "parent_based"}, false},
		{ConfigEntry{"meter_provider.readers.0.periodic", "interval"}, true},
		{ConfigEntry{"meter_provider.readers.1.periodic", "interval"}, false},
		{ConfigEntry{"logger_provider.processors", "batch"}, false},
	}
	for _, c := range cases {
		got, err := HasConfigEntry(config, c.entry)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s / %s: got %v, want %v", c.entry.Path, c.entry.Entry, got, c.want)
		}
	}
}

func load(t *testing.T, features string) (*File, error) {
	t.Helper()
	dir := t.TempDir()
	configs := map[string]string{
		"dotnet": "propagator:\n  composite:\n    - xray: {}\n",
		"java":   "propagator:\n  composite:\n    - xray: {}\n",
	}
	path := filepath.Join(dir, "features.yaml")
	if err := os.WriteFile(path, []byte(features), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path, func(lang string) ([]byte, error) { return []byte(configs[lang]), nil })
}

func values(f *File) []string {
	var out []string
	for _, l := range Languages {
		out = append(out, f.Groups[0].Features[0].Values[l.ID])
	}
	return out
}

func TestConfigRowsFillInFromTheConfigFiles(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: X\n        config: propagator.composite[xray]\n        ruby: yes\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := values(f), []string{"yes", "yes", "no", "no", "yes"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAllRowsFillInEveryLanguage(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: X\n        all: yes\n        java: no\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := values(f), []string{"yes", "no", "yes", "yes", "yes"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestRowErrors(t *testing.T) {
	cases := map[string]string{
		"no value for nodejs":            "      - name: X\n        dotnet: a\n        java: a\n        python: a\n        ruby: a\n",
		"already gives; remove the line": "      - name: X\n        config: propagator.composite[xray]\n        java: yes\n",
		"already the value of all":       "      - name: X\n        all: yes\n        java: yes\n",
		"not written as path[entry]":     "      - name: X\n        config: propagator.composite\n",
		"unknown key":                    "      - name: X\n        all: yes\n        go: yes\n",
	}
	for want, row := range cases {
		_, err := load(t, "groups:\n  - title: G\n    features:\n"+row)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expected an error containing %q, got %v", want, err)
		}
	}
}

func TestRenderNotes(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: F\n        all: no\n        ruby: yes\n        notes:\n          ruby: Only on Linux.\n")
	if err != nil {
		t.Fatal(err)
	}
	out := f.Render()
	if !strings.Contains(out, "| F | — | — | — | — | ✓ ¹ |") {
		t.Errorf("row not rendered as expected:\n%s", out)
	}
	if !strings.Contains(out, "- ¹ Ruby, F: Only on Linux.") {
		t.Errorf("note not rendered as expected:\n%s", out)
	}
}
