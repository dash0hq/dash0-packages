// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// upstreamPinFiles lists every file under packaging/common that pins a version
// this repository does not own.
var upstreamPinFiles = []string{
	"packaging/common/dotnet/release.txt",
	"packaging/common/images/verify-published.txt",
	"packaging/common/injector/git-ref.txt",
	"packaging/common/java/release.txt",
	"packaging/common/nodejs/release.txt",
	"packaging/common/python/pyyaml.txt",
	"packaging/common/python/release.txt",
	"packaging/common/ruby/git-ref.txt",
}

// renovateMarker is the annotation a customManager needs to read a pin: the
// datasource to query and the name to query it for.
var renovateMarker = regexp.MustCompile(`(?m)^#\s*renovate:\s*datasource=\S+\s+depName=\S+\s*$`)

func TestEveryUpstreamPinIsWatchedByRenovate(t *testing.T) {
	patterns := renovateManagerFilePatterns(t)

	for _, pin := range upstreamPinFiles {
		t.Run(pin, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(pin)))
			if err != nil {
				t.Fatal(err)
			}
			if !renovateMarker.Match(content) {
				t.Errorf("%s pins a version this repository does not own and carries no "+
					"renovate marker, so Renovate has no datasource for it and will never "+
					"propose a new release", pin)
			}
			if !slices.ContainsFunc(patterns, func(p *regexp.Regexp) bool { return p.MatchString(pin) }) {
				t.Errorf("no managerFilePatterns entry in .github/renovate.json5 matches %s, "+
					"so Renovate never opens the file and the marker in it does nothing", pin)
			}
		})
	}
}

func TestOnlyUpstreamPinsCarryARenovateMarker(t *testing.T) {
	root := filepath.Join(repoRoot, "packaging", "common")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if !renovateMarker.Match(content) {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if !slices.Contains(upstreamPinFiles, rel) {
			t.Errorf("%s carries a renovate marker but is absent from upstreamPinFiles, so "+
				"Renovate may move a version no test in this package checks", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// renovateManagerFilePatterns returns the managerFilePatterns of every
// customManager in .github/renovate.json5, compiled as regular expressions.
func renovateManagerFilePatterns(t *testing.T) []*regexp.Regexp {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(repoRoot, ".github", "renovate.json5"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		CustomManagers []struct {
			ManagerFilePatterns []string `yaml:"managerFilePatterns"`
		} `yaml:"customManagers"`
	}
	if err := yaml.Unmarshal([]byte(withoutJSON5Comments(string(content))), &config); err != nil {
		t.Fatalf(".github/renovate.json5 does not parse once its comments are removed: %v", err)
	}
	if len(config.CustomManagers) == 0 {
		t.Fatal(".github/renovate.json5 declares no customManagers")
	}

	var patterns []*regexp.Regexp
	for _, manager := range config.CustomManagers {
		for _, pattern := range manager.ManagerFilePatterns {
			body, ok := strings.CutPrefix(pattern, "/")
			if !ok {
				t.Fatalf("managerFilePatterns entry %q is not the /regex/ form this check "+
					"knows how to evaluate; teach it the glob form or restore the regex form",
					pattern)
			}
			body, ok = strings.CutSuffix(body, "/")
			if !ok {
				t.Fatalf("managerFilePatterns entry %q opens with / and does not close with "+
					"one, so Renovate reads it as a glob that matches nothing", pattern)
			}
			compiled, err := regexp.Compile(body)
			if err != nil {
				t.Fatalf("managerFilePatterns entry %q does not compile: %v", pattern, err)
			}
			patterns = append(patterns, compiled)
		}
	}
	return patterns
}
