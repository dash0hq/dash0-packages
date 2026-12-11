// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dash0hq/dash0-packages/internal/features"
)

// TestFeatureMatrixIsUpToDate fails when docs/features.md no longer matches
// what docs/features.yaml and the shipped otel-config.yaml files produce:
// features.yaml was edited, an otel-config.yaml entry a row reads was added or
// removed, or features.md was edited by hand.
func TestFeatureMatrixIsUpToDate(t *testing.T) {
	docsDir := filepath.Join(repoRoot, "docs")
	commonDir := filepath.Join(repoRoot, "packaging", "common")
	f, err := features.Load(filepath.Join(docsDir, "features.yaml"), features.FileConfigs(commonDir))
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(docsDir, "features.md"))
	if err != nil {
		t.Fatal(err)
	}
	if f.Render() != string(current) {
		t.Error("docs/features.md is out of date; run `make features`, and edit docs/features.yaml rather than features.md")
	}
}

// TestFeatureMatrixIsNotPublished fails when the website sync would copy the
// feature matrix or its source: they record what the language packages do for
// the people working on this repository, and are not user documentation.
func TestFeatureMatrixIsNotPublished(t *testing.T) {
	transformations, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "sync-docs", "transformations.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"features.md", "features.yaml", "Features by language"} {
		if strings.Contains(string(transformations), name) {
			t.Errorf("the website sync names %q; the feature matrix stays out of the public docs", name)
		}
	}
	for _, path := range []string{"packaging/common/features.yaml", "packaging/common/features.md"} {
		if _, err := os.Stat(filepath.Join(repoRoot, path)); err == nil {
			t.Errorf("%s exists; the feature matrix lives in docs/, outside the synced and packaged directory", path)
		}
	}
	readme, err := os.ReadFile(filepath.Join(repoRoot, "packaging", "common", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(readme), features.Title[2:]) {
		t.Error("packaging/common/README.md, which the website publishes, contains the feature matrix")
	}
}
