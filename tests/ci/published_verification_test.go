// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package ci

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	publishedVerificationWorkflow = ".github/workflows/verify-published-repository.yml"
	publishedVerificationImages   = "packaging/common/images/verify-published.txt"
)

var (
	containerStart = regexp.MustCompile(`(?s)docker run (.*?)bash -euo pipefail -c '`)
	nonZeroExit    = regexp.MustCompile(`^exit [1-9][0-9]*$`)
	sameLineExit   = regexp.MustCompile(`;\s*exit [1-9][0-9]*\s*;`)
	pinnedImage    = regexp.MustCompile(`^[^\s:@]+:[^\s:@]+@sha256:[0-9a-f]{64}$`)
)

var distributionsUnderTest = map[string][]string{
	"apt": {"debian:", "ubuntu:"},
	"rpm": {"fedora:", "amazonlinux:"},
}

var signatureEvidence = map[string]string{
	"apt": "NO_PUBKEY",
	"rpm": "signature verification error",
}

var packageOwnedPaths = []string{
	"/usr/share/keyrings/dash0-archive-keyring.pgp",
	"/etc/apt/sources.list.d/dash0.sources",
	"/etc/pki/rpm-gpg/RPM-GPG-KEY-dash0",
}

type publishedVerificationStep struct {
	Name            string            `yaml:"name"`
	Run             string            `yaml:"run"`
	If              string            `yaml:"if"`
	ContinueOnError any               `yaml:"continue-on-error"`
	Env             map[string]string `yaml:"env"`
}

type publishedVerificationJob struct {
	If       string `yaml:"if"`
	Needs    any    `yaml:"needs"`
	Strategy struct {
		FailFast *bool `yaml:"fail-fast"`
		Matrix   struct {
			Image   string              `yaml:"image"`
			Include []map[string]string `yaml:"include"`
			Exclude []map[string]string `yaml:"exclude"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
	ContinueOnError any                         `yaml:"continue-on-error"`
	Env             map[string]string           `yaml:"env"`
	Steps           []publishedVerificationStep `yaml:"steps"`
}

func publishedVerificationJobsInOrder(t *testing.T) ([]string, map[string]publishedVerificationJob) {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(publishedVerificationWorkflow)))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]publishedVerificationJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatalf("%s does not parse as YAML: %v", publishedVerificationWorkflow, err)
	}
	if len(workflow.Jobs) == 0 {
		t.Fatalf("%s declares no job at all", publishedVerificationWorkflow)
	}

	names := make([]string, 0, len(workflow.Jobs))
	for name := range workflow.Jobs {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		for _, step := range workflow.Jobs[name].Steps {
			started := strings.Count(step.Run, "docker run")
			if read := len(containerStart.FindAllString(step.Run, -1)); read != started {
				t.Fatalf("step %q of the %s job starts %d container(s) and %d of them open with %q, so the rest are invisible to every check in this file and would be reported as a job that starts no container at all",
					step.Name, name, started, read, "bash -euo pipefail -c '")
			}
		}
	}

	return names, workflow.Jobs
}

func TestPublishedVerificationStartsEveryContainerOnTheImageItsMatrixNames(t *testing.T) {
	names, jobs := publishedVerificationJobsInOrder(t)
	images := publishedVerificationPinnedImages(t)

	for _, name := range names {
		job := jobs[name]

		containers := 0
		for _, step := range job.Steps {
			startedContainers := containerStart.FindAllStringSubmatch(step.Run, -1)
			if len(startedContainers) == 0 {
				continue
			}
			for _, started := range startedContainers {
				containers++
				arguments := strings.Fields(started[1])
				if len(arguments) == 0 {
					t.Errorf("step %q of the %s job runs docker with no argument before the container command, so which image it starts cannot be read off the step",
						step.Name, name)
					continue
				}
				if image := arguments[len(arguments)-1]; image != `"${IMAGE}"` {
					t.Errorf("step %q of the %s job starts a container on %s, so that step covers one image however many the matrix of the job names",
						step.Name, name, image)
				}
			}
			if pinned, declared := step.Env["IMAGE"]; declared {
				t.Errorf("step %q of the %s job declares IMAGE as %q in its own env, which takes precedence over the env of the job, so the step reads ${IMAGE} and still runs on one image",
					step.Name, name, pinned)
			}
		}
		if containers == 0 {
			if _, declared := distributionsUnderTest[name]; declared {
				t.Errorf("the %s job starts no container at all, and %s names the distributions it has to install the published repository from, so every check in this file skips the job while its matrix goes on naming images nothing runs on",
					name, "distributionsUnderTest")
			}
			continue
		}

		if dropped := job.Strategy.Matrix.Exclude; len(dropped) > 0 {
			t.Errorf("the matrix of the %s job excludes %v, so an image its own image list still names never runs; take the image out of the list instead",
				name, dropped)
		}
		if added := job.Strategy.Matrix.Include; len(added) > 0 {
			t.Errorf("the matrix of the %s job includes %v, so it runs on an image its own image list does not name and the checks below read the wrong set; put the image in the list instead",
				name, added)
		}

		required, declared := distributionsUnderTest[name]
		if !declared {
			t.Errorf("the %s job starts containers and %s names no distribution it has to cover, so its matrix may name any image at all",
				name, "distributionsUnderTest")
		}
		if want := "${{ fromJSON(needs.images.outputs." + name + ") }}"; job.Strategy.Matrix.Image != want {
			t.Errorf("the matrix of the %s job takes its images from %q rather than %q, so they are not the ones %s pins",
				name, job.Strategy.Matrix.Image, want, publishedVerificationImages)
		}
		if fmt.Sprint(job.Needs) != "images" {
			t.Errorf("the %s job needs %v rather than the images job, so its matrix cannot read the images %s pins",
				name, job.Needs, publishedVerificationImages)
		}
		for _, distribution := range required {
			if !slices.ContainsFunc(images[name], func(image string) bool {
				return strings.HasPrefix(image, distribution)
			}) {
				t.Errorf("%s pins %v for the %s job and none of them is a %s image, so the published repository is no longer installed from one of the distributions the EC2 install documentation sends a reader to",
					publishedVerificationImages, images[name], name, strings.TrimSuffix(distribution, ":"))
			}
		}
		if declared := job.Env["IMAGE"]; declared != "${{ matrix.image }}" {
			t.Errorf("the %s job starts its containers on ${IMAGE} and declares IMAGE as %q, so what those containers run on is not what its matrix names",
				name, declared)
		}
	}
}

func TestPublishedVerificationRefusesAWrongKeyOnEveryImageItInstallsOn(t *testing.T) {
	names, jobs := publishedVerificationJobsInOrder(t)

	for _, name := range names {
		job := jobs[name]

		installs, refusals := 0, 0
		for _, step := range job.Steps {
			if !containerStart.MatchString(step.Run) {
				continue
			}
			if !strings.Contains(step.Run, "-ACCEPTED") || !strings.Contains(step.Run, "-REFUSED") {
				installs++
				continue
			}
			refusals++

			if guards := strings.Count(step.Run, "tested nothing"); guards < 2 {
				t.Errorf("step %q of the %s job carries %d guard(s) reporting that the step tested nothing, and it needs one for the setup and one for the outcome, so on an image where the setup fails the step could still report success",
					step.Name, name, guards)
			}

			lines := strings.Split(step.Run, "\n")

			evidence, named := signatureEvidence[name]
			if !named {
				t.Errorf("step %q of the %s job refuses a wrong key and %s names no string its refusal has to show, so any refusal would count, including one no signature check produced",
					step.Name, name, "signatureEvidence")
				continue
			}
			for _, wanted := range []string{"SETUP-OK", evidence} {
				guarded := false
				for at, line := range lines {
					if !strings.Contains(line, wanted) || !strings.Contains(line, "grep") {
						continue
					}
					if at+1 < len(lines) && strings.Contains(lines[at+1], "::error::") {
						guarded = true
					}
				}
				if !guarded {
					t.Errorf("step %q of the %s job never greps its captured output for %q under a guard that reports an error, so what the container did is read off something other than %q and a refusal that proves nothing still passes",
						step.Name, name, wanted, wanted)
				}
			}

			for at, line := range lines {
				if !strings.Contains(line, "::error::") {
					continue
				}
				following := ""
				if at+1 < len(lines) {
					following = strings.TrimSpace(lines[at+1])
				}
				if !nonZeroExit.MatchString(following) && !sameLineExit.MatchString(line) {
					t.Errorf("step %q of the %s job reports %q and then runs %q, and an error annotation on its own leaves the step exiting 0, so the job would report success on an image where the container was handed a wrong key and took it",
						step.Name, name, strings.TrimSpace(line), following)
				}
			}
		}

		if installs+refusals == 0 {
			continue
		}
		if installs == 0 {
			t.Errorf("the %s job starts %d container(s) and none of them installs from the published repository, so the images of its matrix prove only that a wrong key is refused, which is what happens when nothing can be installed at all",
				name, refusals)
		}
		if refusals == 0 {
			t.Errorf("the %s job installs from the published repository on every image of its matrix and never requires a wrong key to be refused, so every image it adds widens the coverage of the install and leaves the refusal where it was",
				name)
		}
	}
}

func TestPublishedVerificationReadsTheFingerprintFromAFileNoPackageOwns(t *testing.T) {
	names, jobs := publishedVerificationJobsInOrder(t)

	for _, name := range names {
		for _, step := range jobs[name].Steps {
			body := strings.ReplaceAll(step.Run, "\\\n", " ")

			owned := map[string]string{}
			for _, path := range packageOwnedPaths {
				owned[path] = "packageOwnedPaths"
			}
			downloaded := map[string]bool{}
			for _, line := range strings.Split(body, "\n") {
				fields := strings.Fields(line)
				if !slices.Contains(fields, "curl") {
					continue
				}
				for at, field := range fields {
					if field == "-o" && at+1 < len(fields) {
						downloaded[strings.Trim(fields[at+1], `"'`)] = true
					}
				}
			}

			for _, line := range strings.Split(body, "\n") {
				query := ""
				switch {
				case strings.Contains(line, "dpkg -S "):
					query = "dpkg -S"
				case strings.Contains(line, "rpm -qf "):
					query = "rpm -qf"
				default:
					continue
				}
				for _, field := range strings.Fields(line) {
					if path := strings.Trim(field, `"'`); strings.HasPrefix(path, "/") {
						owned[path] = query
					}
				}
			}

			lines := strings.Split(body, "\n")
			for at, line := range lines {
				if !strings.Contains(line, "gpg --show-keys") {
					continue
				}
				for _, earlier := range lines[:at] {
					if strings.Contains(earlier, "install") && strings.Contains(earlier, "dash0-") {
						t.Errorf("step %q of the %s job installs at %q above the gpg --show-keys at %q, so a package of the published repository is unpacked before the fingerprint of the published keyring is read and whatever it writes decides what the comparison reads",
							step.Name, name, strings.TrimSpace(earlier), strings.TrimSpace(line))
					}
				}
				named := false
				for _, field := range strings.Fields(line) {
					path := strings.Trim(field, `"'`)
					if query, isOwned := owned[path]; isOwned {
						t.Errorf("step %q of the %s job reads the fingerprint off %s, which %s gives as a path a dash0 package owns, so installing that package overwrites the file and the comparison stops reading what the publish served",
							step.Name, name, path, query)
					}
					if downloaded[path] {
						named = true
					}
				}
				if !named {
					t.Errorf("step %q of the %s job runs gpg --show-keys on a path no curl of the same step downloaded to, so the fingerprint compared against repo/keys/EXPECTED_FPR is read off a file something other than the publish wrote",
						step.Name, name)
				}
			}
		}
	}
}

func TestPublishedVerificationLetsNoImageOfItsMatrixOptOutOfAStep(t *testing.T) {
	names, jobs := publishedVerificationJobsInOrder(t)

	for _, name := range names {
		job := jobs[name]

		containerSteps := make([]publishedVerificationStep, 0, len(job.Steps))
		for _, step := range job.Steps {
			if containerStart.MatchString(step.Run) {
				containerSteps = append(containerSteps, step)
			}
		}
		if len(containerSteps) == 0 {
			continue
		}

		if job.If != "" {
			t.Errorf("the %s job is conditional on %q, so which of its images reach the published repository at all depends on something other than its matrix",
				name, job.If)
		}
		if job.ContinueOnError != nil && job.ContinueOnError != false {
			t.Errorf("the %s job sets continue-on-error to %v, so an image that fails to install from the published repository leaves the job reporting success",
				name, job.ContinueOnError)
		}
		if job.Strategy.FailFast == nil || *job.Strategy.FailFast {
			t.Errorf("the %s job leaves fail-fast at its default of true, so the first image to fail cancels the others and a publish broken on two images is reported against one",
				name)
		}

		for _, step := range containerSteps {
			for _, line := range strings.Split(strings.ReplaceAll(step.Run, "\\\n", " "), "\n") {
				if strings.Contains(line, "IMAGE") && !strings.Contains(line, "docker run") {
					t.Errorf("step %q of the %s job reads IMAGE at %q, away from the docker run that starts its container, so the step decides for itself which images of the matrix it does anything on",
						step.Name, name, strings.TrimSpace(line))
				}
			}
		}

		for _, step := range job.Steps {
			if step.If != "" {
				t.Errorf("step %q of the %s job is conditional on %q, so it runs on some images of the matrix and not on others",
					step.Name, name, step.If)
			}
			if step.ContinueOnError != nil && step.ContinueOnError != false {
				t.Errorf("step %q of the %s job sets continue-on-error to %v, so what it proves about an image does not decide whether that image passes",
					step.Name, name, step.ContinueOnError)
			}
		}
	}
}

// publishedVerificationPinnedImages reads the images each job of the workflow
// runs on, keyed by job, and refuses a line that does not pin its image by
// digest or names a job no check in this file knows.
func publishedVerificationPinnedImages(t *testing.T) map[string][]string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(publishedVerificationImages)))
	if err != nil {
		t.Fatal(err)
	}
	images := map[string][]string{}
	lines := bufio.NewScanner(bytes.NewReader(content))
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Errorf("%s carries %q, which is not \"<job> <image>:<tag>@<digest>\"", publishedVerificationImages, line)
			continue
		}
		job, image := fields[0], fields[1]
		if _, known := distributionsUnderTest[job]; !known {
			t.Errorf("%s pins %s for a job named %q, which distributionsUnderTest does not name, so no job of the workflow runs on it",
				publishedVerificationImages, image, job)
		}
		if !pinnedImage.MatchString(image) {
			t.Errorf("%s names %s, which is not pinned by digest, so each publish is verified on whatever the tag points at when the runner pulls it",
				publishedVerificationImages, image)
		}
		images[job] = append(images[job], image)
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	return images
}
