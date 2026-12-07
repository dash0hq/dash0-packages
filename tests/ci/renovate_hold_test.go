// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	distributionPinGlob  = "packaging/common/**"
	distributionPinEvent = "first successful production publish"
)

func TestRenovateHoldsTheDistributionPinsUntilTheFirstProductionPublish(t *testing.T) {
	rules := renovatePackageRules(t)

	var matching []int
	for i, rule := range rules {
		if matchesDistributionPins(rule) {
			matching = append(matching, i)
		}
	}
	if len(matching) == 0 {
		t.Fatalf("no packageRules entry in .github/renovate.json5 has %q in matchFileNames, "+
			"so nothing holds the distribution pins", distributionPinGlob)
	}

	held := -1
	for _, i := range matching {
		if rules[i]["dependencyDashboardApproval"] == true && soleMatcherIsFileNames(rules[i]) {
			held = i
			break
		}
	}
	if held < 0 {
		t.Fatalf("no packageRules entry matching %q sets dependencyDashboardApproval to true "+
			"with matchFileNames as its only matcher, so Renovate either skips the entry or "+
			"opens a deps(packaging): pull request the moment a distribution publishes, and "+
			"the versions the first production publish ships are no longer frozen; delete "+
			"this test when that publish has succeeded", distributionPinGlob)
	}

	category, _ := rules[held]["dependencyDashboardCategory"].(string)
	if !strings.Contains(category, distributionPinEvent) {
		t.Errorf("the dependencyDashboardCategory of the entry that holds the pins is %q, "+
			"which does not contain %q, so the dependency dashboard lists the held updates "+
			"without saying what lifts the hold", category, distributionPinEvent)
	}

	for _, i := range matching {
		if rules[i]["enabled"] == false {
			t.Errorf("packageRules entry %d matches %q and disables it, which drops the "+
				"distribution updates from the dependency dashboard instead of listing them "+
				"as held", i, distributionPinGlob)
		}
		if i <= held {
			continue
		}
		if approval, named := rules[i]["dependencyDashboardApproval"]; named && approval != true {
			t.Errorf("packageRules entry %d matches %q after the entry that holds the pins "+
				"and sets dependencyDashboardApproval to %v, and Renovate applies the rules "+
				"in order, so the later entry decides and the hold is gone",
				i, distributionPinGlob, approval)
		}
	}
}

// renovatePackageRules returns the packageRules array of .github/renovate.json5,
// parsed with its comments removed.
func renovatePackageRules(t *testing.T) []map[string]any {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(repoRoot, ".github", "renovate.json5"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		PackageRules []map[string]any `yaml:"packageRules"`
	}
	if err := yaml.Unmarshal([]byte(withoutJSON5Comments(string(content))), &config); err != nil {
		t.Fatalf(".github/renovate.json5 does not parse once its comments are removed: %v", err)
	}
	if len(config.PackageRules) == 0 {
		t.Fatal(".github/renovate.json5 declares no packageRules")
	}
	return config.PackageRules
}

// matchesDistributionPins reports whether rule lists the distribution pin glob
// in its matchFileNames.
func matchesDistributionPins(rule map[string]any) bool {
	names, ok := rule["matchFileNames"].([]any)
	return ok && slices.Contains(names, any(distributionPinGlob))
}

// soleMatcherIsFileNames reports whether matchFileNames is the only key of rule
// whose name begins with "match".
func soleMatcherIsFileNames(rule map[string]any) bool {
	for key := range rule {
		if strings.HasPrefix(key, "match") && key != "matchFileNames" {
			return false
		}
	}
	return true
}

// withoutJSON5Comments returns src with its line and block comments replaced by
// nothing, leaving every comment-like run inside a string literal untouched.
func withoutJSON5Comments(src string) string {
	var out strings.Builder
	var quote byte
	inLine, inBlock := false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case inLine:
			if c == '\n' {
				inLine = false
				out.WriteByte(c)
			}
		case inBlock:
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlock = false
				i++
			}
		case quote != 0:
			out.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				out.WriteByte(src[i])
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
			out.WriteByte(c)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			inLine = true
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			inBlock = true
			i++
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}
