// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	e2eDir = "tests/e2e"

	// A job running a suite is recognized by this prefix, so the check follows
	// the suites into any workflow and is not tied to one spelling of the run
	// line.
	e2eRunPrefix = "make e2e-"
)

// e2eMatrixRun is the only form of e2eRunPrefix whose suites can be checked:
// one suite per matrix entry.
var e2eMatrixRun = regexp.MustCompile(`make e2e-\$\{\{\s*matrix\.suite\s*\}\}`)

// e2ePlannedMatrix is a matrix read from another job's output. The job it
// names has to build it with e2eMatrixScript, which lists every suite's
// targets and fails when a suite has none.
var e2ePlannedMatrix = regexp.MustCompile(`^\$\{\{\s*fromJSON\(needs\.([\w-]+)\.outputs\.matrix\)\s*\}\}$`)

const e2eMatrixScript = "tests/e2e/matrix.sh"

// nonSuiteDirs are directories under tests/e2e that hold shared code, not a
// suite with a make target and a matrix entry.
var nonSuiteDirs = []string{"harness"}

type workflowJob struct {
	Strategy struct {
		Matrix any `yaml:"matrix"`
	} `yaml:"strategy"`
	Steps []struct {
		Run string `yaml:"run"`
	} `yaml:"steps"`
}

func TestEndToEndMatricesListEverySuite(t *testing.T) {
	suites := endToEndSuites(t)

	paths, err := filepath.Glob(filepath.Join(repoRoot, ".github", "workflows", "*.y*ml"))
	if err != nil {
		t.Fatal(err)
	}

	found := 0
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Jobs map[string]workflowJob `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(content, &workflow); err != nil {
			t.Fatalf("%s does not parse as YAML: %v", path, err)
		}

		for name, job := range workflow.Jobs {
			where := filepath.Base(path) + " job " + name
			matrixRun, otherRun := e2eRuns(job)
			if otherRun != "" {
				t.Errorf("%s runs %q, which names its suite outside the matrix, so which suites "+
					"it covers cannot be checked; use make e2e-${{ matrix.suite }}", where, otherRun)
			}
			if !matrixRun {
				continue
			}
			found++

			if planned, ok := job.Strategy.Matrix.(string); ok {
				m := e2ePlannedMatrix.FindStringSubmatch(planned)
				if m == nil {
					t.Errorf("%s takes its matrix from %q, which is not the output of a job running %s, "+
						"so which suites it runs cannot be checked", where, planned, e2eMatrixScript)
					continue
				}
				if !runsLine(workflow.Jobs[m[1]], e2eMatrixScript) {
					t.Errorf("%s takes its matrix from job %s, which does not run %s, so which suites "+
						"it runs cannot be checked", where, m[1], e2eMatrixScript)
				}
				continue
			}

			listed, err := matrixSuites(job.Strategy.Matrix)
			if err != nil {
				t.Errorf("%s runs the suites from its matrix, but %v, so which suites it runs "+
					"cannot be checked", where, err)
				continue
			}
			for _, suite := range suites {
				if !slices.Contains(listed, suite) {
					t.Errorf("%s does not list %q, so %s/%s never runs in that job", where, suite, e2eDir, suite)
				}
			}
			for _, suite := range listed {
				if !slices.Contains(suites, suite) {
					t.Errorf("%s lists %q, but %s/%s holds no tests", where, suite, e2eDir, suite)
				}
			}
		}
	}

	// Without this, changing the run line would leave the test passing while
	// checking nothing.
	if found == 0 {
		t.Fatalf("no workflow job runs make e2e-${{ matrix.suite }}, so no end-to-end matrix was checked")
	}
}

func TestMakefileHasATargetForEverySuite(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repoRoot, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(content), "\n")

	for _, suite := range endToEndSuites(t) {
		target := "e2e-" + suite
		recipe, declared := makeRecipe(lines, target)
		if !declared {
			t.Errorf("the Makefile has no %s target, so the workflow matrix entry for %q fails", target, suite)
			continue
		}
		if !strings.Contains(recipe, "./"+e2eDir+"/"+suite+"/") {
			t.Errorf("the %s target does not test ./%s/%s/\nrecipe:\n%s", target, e2eDir, suite, recipe)
		}
	}
}

// endToEndSuites returns the directories under tests/e2e that hold tests,
// other than nonSuiteDirs.
func endToEndSuites(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(repoRoot, e2eDir))
	if err != nil {
		t.Fatal(err)
	}
	var suites []string
	for _, entry := range entries {
		if !entry.IsDir() || slices.Contains(nonSuiteDirs, entry.Name()) {
			continue
		}
		tests, err := filepath.Glob(filepath.Join(repoRoot, e2eDir, entry.Name(), "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(tests) > 0 {
			suites = append(suites, entry.Name())
		}
	}
	if len(suites) == 0 {
		t.Fatalf("found no suites under %s", e2eDir)
	}
	return suites
}

// e2eRuns reports whether a job runs the suites from its matrix, and returns
// the first run line that invokes a suite target any other way.
func e2eRuns(job workflowJob) (matrixRun bool, otherRun string) {
	for _, step := range job.Steps {
		for _, line := range strings.Split(step.Run, "\n") {
			if !strings.Contains(line, e2eRunPrefix) {
				continue
			}
			if e2eMatrixRun.MatchString(line) {
				matrixRun = true
			} else if otherRun == "" {
				otherRun = strings.TrimSpace(line)
			}
		}
	}
	return matrixRun, otherRun
}

// runsLine reports whether a step of job runs a line containing command.
func runsLine(job workflowJob, command string) bool {
	for _, step := range job.Steps {
		for _, line := range strings.Split(step.Run, "\n") {
			if strings.Contains(line, command) {
				return true
			}
		}
	}
	return false
}

// matrixSuites returns the suites a matrix runs: its suite list plus any
// suite its include entries add. It rejects a matrix it cannot read
// literally, and one with exclude, which can drop a suite without the list
// showing it.
func matrixSuites(matrix any) ([]string, error) {
	m, ok := matrix.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("its matrix is not a literal mapping")
	}
	if _, ok := m["exclude"]; ok {
		return nil, fmt.Errorf("its matrix uses exclude")
	}

	var suites []string
	if list, ok := m["suite"]; ok {
		values, ok := list.([]any)
		if !ok {
			return nil, fmt.Errorf("its matrix suite is not a literal list")
		}
		for _, value := range values {
			suite, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("its matrix suite list holds %v", value)
			}
			suites = append(suites, suite)
		}
	}

	if include, ok := m["include"]; ok {
		entries, ok := include.([]any)
		if !ok {
			return nil, fmt.Errorf("its matrix include is not a literal list")
		}
		for _, entry := range entries {
			fields, ok := entry.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("its matrix include holds %v", entry)
			}
			if suite, ok := fields["suite"].(string); ok && !slices.Contains(suites, suite) {
				suites = append(suites, suite)
			}
		}
	}

	if len(suites) == 0 {
		return nil, fmt.Errorf("its matrix names no suite")
	}
	return suites, nil
}

// makeRecipe returns the recipe lines of target, and whether it is declared.
func makeRecipe(lines []string, target string) (string, bool) {
	for i, line := range lines {
		if !strings.HasPrefix(line, target+":") {
			continue
		}
		var recipe []string
		for _, next := range lines[i+1:] {
			if !strings.HasPrefix(next, "\t") {
				break
			}
			recipe = append(recipe, next)
		}
		return strings.Join(recipe, "\n"), true
	}
	return "", false
}
