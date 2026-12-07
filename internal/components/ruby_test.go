// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"os"
	"path/filepath"
	"testing"
)

// distroCheckout writes the parts of a distribution checkout that staging reads.
func distroCheckout(t *testing.T, versionRB string, withEntry bool) string {
	t.Helper()
	src := t.TempDir()
	write := func(rel, content string) {
		path := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib/dash0/opentelemetry/version.rb", versionRB)
	if withEntry {
		write("lib/dash0-opentelemetry.rb", "# entry")
	}
	return src
}

func TestStageRubyDistribution(t *testing.T) {
	src := distroCheckout(t, "module Dash0\n  module OpenTelemetry\n    VERSION = '0.2.0'\n    MINIMUM_RUBY_VERSION = '3.3.0'\n  end\nend\n", true)
	tree := t.TempDir()

	name, err := stageRubyDistribution(src, tree)
	if err != nil {
		t.Fatal(err)
	}
	if name != "dash0-opentelemetry-0.2.0" {
		t.Errorf("name = %q", name)
	}
	if _, err := os.Stat(filepath.Join(tree, "gems", name, "lib", "dash0-opentelemetry.rb")); err != nil {
		t.Error(err)
	}
}

func TestStageRubyDistributionRejectsAnIncompleteCheckout(t *testing.T) {
	t.Run("no VERSION", func(t *testing.T) {
		src := distroCheckout(t, "module Dash0; end\n", true)
		if _, err := stageRubyDistribution(src, t.TempDir()); err == nil {
			t.Fatal("want error, got nil")
		}
	})

	// The entry file requires this file; a tree without it loads nothing.
	t.Run("no entry point", func(t *testing.T) {
		src := distroCheckout(t, "VERSION = '0.2.0'\n", false)
		if _, err := stageRubyDistribution(src, t.TempDir()); err == nil {
			t.Fatal("want error, got nil")
		}
	})
}
