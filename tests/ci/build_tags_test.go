// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package ci checks the repository's test layout against the CI that runs it,
// so a test cannot stop running in CI with every check green.
package ci

import (
	"bufio"
	"go/build/constraint"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

const repoRoot = "../.."

// suiteTags maps each directory whose suites need built packages to the build
// tag that keeps them out of the unit job. Any other tag on a test file takes
// it out of every job.
var suiteTags = map[string]string{
	"tests/e2e":      "e2e",
	"tests/validate": "validate",
}

func TestBuildTagsOnlyExcludePackageDependentSuites(t *testing.T) {
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "build" || (rel != "." && strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") {
			return nil
		}

		expr, err := buildConstraint(path)
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			return nil
		}
		if expr == nil {
			return nil
		}
		want, inSuite := suiteTag(rel)
		if !inSuite {
			t.Errorf("%s has the build constraint %q, so go test ./... skips it and no "+
				"other job runs it; only files under %v may carry one", rel, expr, suiteDirs())
			return nil
		}
		if expr.String() != want {
			t.Errorf("%s has the build constraint %q, but files under its directory must "+
				"use exactly %q, the tag its make target passes", rel, expr, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestVetCoversEverySuiteTag(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^ALL_TEST_TAGS\s*:?=\s*(\S+)\s*$`).FindSubmatch(content)
	if m == nil {
		t.Fatal("the Makefile does not define ALL_TEST_TAGS")
	}
	got := strings.Split(string(m[1]), ",")
	sort.Strings(got)

	var want []string
	for _, tag := range suiteTags {
		want = append(want, tag)
	}
	sort.Strings(want)

	if !slices.Equal(got, want) {
		t.Errorf("ALL_TEST_TAGS is %v but the suite tags are %v, so vet skips the files "+
			"behind any tag missing from it", got, want)
	}
}

// buildConstraint returns the //go:build expression of a Go file, or nil if it
// has none.
func buildConstraint(path string) (constraint.Expr, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "package ") {
			break
		}
		if constraint.IsGoBuild(line) {
			return constraint.Parse(line)
		}
	}
	return nil, scanner.Err()
}

// suiteTag returns the tag required under the suite directory containing rel.
func suiteTag(rel string) (string, bool) {
	for dir, tag := range suiteTags {
		if strings.HasPrefix(rel, dir+"/") {
			return tag, true
		}
	}
	return "", false
}

func suiteDirs() []string {
	dirs := make([]string, 0, len(suiteTags))
	for dir := range suiteTags {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	return dirs
}
