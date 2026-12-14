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

func TestHasConfigEntry(t *testing.T) {
	config := []byte(`
propagator:
  composite:
    - tracecontext: {}
    - xray: {}
tracer_provider:
  sampler:
    always_on: {}
  processors:
    - thread_details: {}
    - batch:
        exporter:
          otlp_http: {}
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
		{ConfigEntry{"tracer_provider.processors.batch.exporter", "otlp_http"}, true},
		{ConfigEntry{"tracer_provider.processors.1.batch.exporter", "otlp_http"}, true},
		{ConfigEntry{"tracer_provider.processors.0.batch.exporter", "otlp_http"}, false},
		{ConfigEntry{"tracer_provider.processors.simple.exporter", "otlp_http"}, false},
		{ConfigEntry{"meter_provider.readers.periodic", "interval"}, true},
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
	return loadWith(t, features, map[string]string{
		"dotnet": "propagator:\n  composite:\n    - xray: {}\n    - b3: {}\n",
		"java":   "propagator:\n  composite:\n    - xray: {}\n",
	})
}

func loadWith(t *testing.T, features string, configs map[string]string) (*File, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "features.yaml")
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

func TestConfigRowsNeedEveryEntry(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: X\n        config:\n          - propagator.composite[xray]\n          - propagator.composite[b3]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := values(f), []string{"yes", "no", "no", "no", "no"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCodeValuesMayEqualTheConfigValue(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: X\n        config: propagator.composite[xray]\n        code:\n          java: yes\n          ruby: yes\n")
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
		"written twice":                  "      - name: X\n        all: yes\n        java: no\n        java: unknown\n",
		"both on its own and under code": "      - name: X\n        config: propagator.composite[xray]\n        java: no\n        code:\n          java: no\n",
		"code applies only to a config":  "      - name: X\n        all: yes\n        code:\n          java: no\n",
		"code for unknown language":      "      - name: X\n        config: propagator.composite[xray]\n        code:\n          go: no\n",
	}
	for want, row := range cases {
		_, err := load(t, "groups:\n  - title: G\n    features:\n"+row)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("expected an error containing %q, got %v", want, err)
		}
	}
}

func TestBrokenConfigIsReportedOnceWithTheOtherErrors(t *testing.T) {
	rows := "groups:\n  - title: G\n    features:\n" +
		"      - name: X\n        config: propagator.composite[xray]\n" +
		"      - name: Y\n        config: propagator.composite[xray]\n" +
		"      - name: Y\n        all: yes\n"
	_, err := loadWith(t, rows, map[string]string{"java": "propagator: [\n"})
	if err == nil {
		t.Fatal("expected errors")
	}
	if got := strings.Count(err.Error(), "java/otel-config.yaml"); got != 1 {
		t.Errorf("the broken file is reported %d times, want once:\n%v", got, err)
	}
	if !strings.Contains(err.Error(), "name used twice") {
		t.Errorf("the duplicate name is not reported alongside:\n%v", err)
	}
}

func TestRenderEscapesPipes(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: A | B\n        all: \"`x | y`\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if out := f.Render(); !strings.Contains(out, "| A \\| B | `x \\| y` |") {
		t.Errorf("pipes not escaped:\n%s", out)
	}
}

func TestRenderLinksEveryLanguagePage(t *testing.T) {
	f, err := load(t, "groups:\n  - title: G\n    features:\n      - name: F\n        all: yes\n")
	if err != nil {
		t.Fatal(err)
	}
	out := f.Render()
	if !strings.HasPrefix(out, "<!-- Generated from docs/features.yaml") {
		t.Errorf("no generated-file comment at the top:\n%s", out)
	}
	if !strings.Contains(out, ": [.NET](../packaging/common/dotnet/README.md), [Java](../packaging/common/java/README.md), "+
		"[Node.js](../packaging/common/nodejs/README.md), [Python](../packaging/common/python/README.md) and [Ruby](../packaging/common/ruby/README.md).\n") {
		t.Errorf("language pages not linked as expected:\n%s", out)
	}
	if strings.HasSuffix(out, "\n\n") || !strings.HasSuffix(out, "\n") {
		t.Errorf("the document should end in exactly one newline: %q", out[len(out)-10:])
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
