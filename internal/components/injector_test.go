// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReadZigVersion(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
		wantErr bool
	}{
		{
			name: "upstream's file shape",
			content: "# See https://ziglang.org/download/ for available versions.\n" +
				"# Keep this in sync with build.zig.zon -> .minimum_zig_version.\n" +
				"ZIG_VERSION=0.16.0\n",
			want: "0.16.0",
		},
		{name: "bare assignment", content: "ZIG_VERSION=0.15.2", want: "0.15.2"},
		// If upstream ever changes the file's shape, the build must stop rather
		// than compile with whatever Zig it can find.
		{name: "bare version", content: "0.16.0\n", wantErr: true},
		{name: "other variable", content: "ZIG_TARGET=x\n", wantErr: true},
		{name: "empty assignment", content: "ZIG_VERSION=\n", wantErr: true},
		{name: "comments only", content: "# nothing here\n", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "zig-version")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}

			got, err := readZigVersion(path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadZigVersionMissingFile(t *testing.T) {
	if _, err := readZigVersion(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("want error, got nil")
	}
}

// TestAllowedEnvVarPrefixes pins the setting the package exists for. Losing
// DASH0_ here would produce a package identical to upstream's in every visible
// way while silently failing to configure the distributions.
func TestAllowedEnvVarPrefixes(t *testing.T) {
	prefixes := strings.Split(allowedEnvVarPrefixes, ",")

	for _, want := range []string{"OTEL_", "DASH0_"} {
		if !slices.Contains(prefixes, want) {
			t.Errorf("allowed prefixes %q missing %q", allowedEnvVarPrefixes, want)
		}
	}
	// The injector matches on prefix, so a value without the underscore would
	// also admit unrelated names such as DASH0BOARD_.
	for _, p := range prefixes {
		if !strings.HasSuffix(p, "_") {
			t.Errorf("prefix %q should end in an underscore", p)
		}
		if strings.TrimSpace(p) != p {
			t.Errorf("prefix %q has surrounding whitespace; the list is split on commas only", p)
		}
	}
}

// TestInjectorManagesThePreloadEntry covers the two hooks the package does
// carry, which are what makes /etc/ld.so.preload correct on a plain install and
// on removal.
func TestInjectorManagesThePreloadEntry(t *testing.T) {
	if Injector.PostInstall == "" {
		t.Error("no PostInstall: installing would not add the ld.so.preload entry")
	}
	if Injector.PreRemove == "" {
		t.Error("no PreRemove: uninstalling would leave a dangling ld.so.preload entry")
	}
}

// TestRpmSwapLimitationIsDocumented is the counterpart to the hook this package
// deliberately does not carry.
//
// On an RPM swap from the upstream injector, rpm runs our %post before erasing
// upstream's, whose %preun then strips the /etc/ld.so.preload entry we wrote —
// so the package installs cleanly and instruments nothing. An RPM %posttrans
// would repair it, and is left out because no host has upstream's injector to
// swap away from. That trade is only defensible while it is written down, so
// this fails if the documentation for it goes away.
func TestRpmSwapLimitationIsDocumented(t *testing.T) {
	for _, doc := range []string{"README.md", "opentelemetry-injector.8.tmpl"} {
		path := filepath.Join("..", "..", "packaging", "common", injectorName, doc)
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"ld.so.preload", "opentelemetry-injector"} {
			if !strings.Contains(string(text), want) {
				t.Errorf("%s does not mention %q; the RPM swap limitation must stay documented", doc, want)
			}
		}
		// The remedy matters more than the diagnosis: an operator who hits this
		// needs to be told what to run.
		if !strings.Contains(string(text), "reinstall") {
			t.Errorf("%s documents no remedy for the RPM swap limitation", doc)
		}
	}
}
