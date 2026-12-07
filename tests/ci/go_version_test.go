// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var goDirective = regexp.MustCompile(`(?m)^go (\d+\.\d+(?:\.\d+)?)\s*$`)

var goVersionDeclaration = regexp.MustCompile(`(?m)^\s*GO_VERSION:\s*"?(\S+?)"?\s*$`)

// TestEveryWorkflowPinsTheGoVersionGoModRequires checks that every GO_VERSION
// a workflow declares is the version named by the go directive in go.mod.
func TestEveryWorkflowPinsTheGoVersionGoModRequires(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	directive := goDirective.FindSubmatch(mod)
	if directive == nil {
		t.Fatal("go.mod declares no go directive, so there is nothing for a workflow to agree with")
	}
	required := string(directive[1])

	workflows, err := filepath.Glob(filepath.Join(repoRoot, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(workflows) == 0 {
		t.Fatal("no workflow was read, so this check would pass without examining anything")
	}

	declarations := 0
	for _, workflow := range workflows {
		content, err := os.ReadFile(workflow)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(workflow)
		for _, match := range goVersionDeclaration.FindAllSubmatch(content, -1) {
			declarations++
			declared := string(match[1])
			if declared != required {
				t.Errorf(".github/workflows/%s declares GO_VERSION %q while go.mod requires go %q; "+
					"actions/setup-go sets GOTOOLCHAIN=local, so every job in that workflow stops "+
					"with \"go.mod requires go >= %s\" before it compiles anything",
					name, declared, required, required)
			}
		}
	}
	if declarations == 0 {
		t.Error("no workflow declares GO_VERSION, so either the toolchain moved somewhere this " +
			"check does not read or the check has gone stale")
	}
}
