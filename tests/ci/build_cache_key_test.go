// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

const setupGoAction = "./.github/actions/setup-go"

type setupGoWorkflow struct {
	Jobs map[string]struct {
		Steps []struct {
			Uses string            `yaml:"uses"`
			With map[string]string `yaml:"with"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// TestEverySetupGoCallSitePassesADistinctBuildCacheKey checks that every step
// using .github/actions/setup-go passes build-cache-key, and that no two jobs
// in one workflow pass the same value.
func TestEverySetupGoCallSitePassesADistinctBuildCacheKey(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repoRoot, ".github", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no workflow was read, so this check would pass without examining anything")
	}

	callSites := 0
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var workflow setupGoWorkflow
		if err := yaml.Unmarshal(content, &workflow); err != nil {
			t.Fatalf("%s does not parse as YAML: %v", path, err)
		}

		seen := map[string]string{}
		for name, job := range workflow.Jobs {
			where := filepath.Base(path) + " job " + name
			for _, step := range job.Steps {
				if step.Uses != setupGoAction {
					continue
				}
				callSites++

				key := step.With["build-cache-key"]
				if key == "" {
					t.Errorf("%s uses %s without build-cache-key, so its Go build cache key "+
						"collapses to the value every other key-less job computes and only one "+
						"of them ever saves a cache", where, setupGoAction)
					continue
				}
				if first, duplicate := seen[key]; duplicate {
					t.Errorf("%s passes build-cache-key %q, already passed by %s; two jobs "+
						"sharing a key race to reserve it and the loser saves nothing",
						where, key, first)
					continue
				}
				seen[key] = where
			}
		}
	}

	if callSites == 0 {
		t.Error("no workflow uses " + setupGoAction + ", so either the action moved somewhere " +
			"this check does not read or the check has gone stale")
	}
}
