// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dash0hq/dash0-packages/internal/features"
)

// TestFeatureMatrixIsUpToDate fails when the "Features by language" section
// of packaging/common/README.md no longer matches what features.yaml and the
// shipped otel-config.yaml files produce: features.yaml was edited, an
// otel-config.yaml entry a row reads was added or removed, or the section was
// edited by hand.
func TestFeatureMatrixIsUpToDate(t *testing.T) {
	commonDir := filepath.Join(repoRoot, "packaging", "common")
	f, err := features.Load(filepath.Join(commonDir, "features.yaml"), features.FileConfigs(commonDir))
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join(commonDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := features.Splice(string(readme), f.Render())
	if err != nil {
		t.Fatalf("packaging/common/README.md: %v", err)
	}
	if want != string(readme) {
		t.Errorf("the %q section of packaging/common/README.md is out of date; run `make features`, "+
			"and edit packaging/common/features.yaml rather than the section", features.SectionHeading)
	}
}
