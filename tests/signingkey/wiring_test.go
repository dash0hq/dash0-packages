// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package signingkey

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	expiryJobName            = "signing-key-expiry"
	providerScript           = "repo/pkcs11-provider.sh"
	bridgeScript             = "repo/kms-gpg-bridge.sh"
	guardScript              = "repo/require-nonexpiring-signing-key.sh"
	guardCertificate         = "repo/keys/dash0.asc"
	soleTrigger              = "workflow_dispatch"
	verifyWorkflowFile       = "verify-published-repository.yml"
	trustedFingerprintScript = "repo/trusted-fingerprints.sh"
	containerOpener          = "bash -euo pipefail -c '"
	workDirectory            = "mktemp -d"
	arrivingList             = "TRUSTED_FPRS"
	extractedList            = "published.fpr"
	matrixImage              = "stand-in-for-the-image-the-matrix-supplies"
)

var (
	workflowExpression    = regexp.MustCompile(`\$\{\{([^}]*)\}\}`)
	namesAFingerprint     = regexp.MustCompile(`(?i)fingerprint|fpr|primary|subkey`)
	fingerprintInputNames = regexp.MustCompile(`(?i)fingerprint|fpr`)
)

var guardRefusal = strings.Join([]string{
	"ERROR: a key that Dash0 package signatures depend on carries an expiry.",
	"  " + guardCertificate + ": signing subkey B0B022795035A1BCE15D9287765C691BC91AE376 expires 2027-10-27",
}, "\n")

type workflowStep struct {
	Name            string         `yaml:"name"`
	Run             string         `yaml:"run"`
	If              string         `yaml:"if"`
	ContinueOnError any            `yaml:"continue-on-error"`
	Env             map[string]any `yaml:"env"`
}

type workflowJob struct {
	Needs           any            `yaml:"needs"`
	RunsOn          any            `yaml:"runs-on"`
	Environment     any            `yaml:"environment"`
	If              string         `yaml:"if"`
	ContinueOnError any            `yaml:"continue-on-error"`
	Env             map[string]any `yaml:"env"`
	Uses            string         `yaml:"uses"`
	With            map[string]any `yaml:"with"`
	Steps           []workflowStep `yaml:"steps"`
}

type calledWorkflow struct {
	On struct {
		WorkflowCall struct {
			Inputs map[string]any `yaml:"inputs"`
		} `yaml:"workflow_call"`
	} `yaml:"on"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

func TestPublishWorkflowRunsTheGuardAgainstTheRepositoryCertificate(t *testing.T) {
	job := publishWorkflowJob(t, expiryJobName)

	if job.If != "" {
		t.Errorf("the %s job is conditional on %q, so whether the certificate is checked at all depends on something other than the certificate",
			expiryJobName, job.If)
	}
	if job.ContinueOnError != nil && job.ContinueOnError != false {
		t.Errorf("the %s job sets continue-on-error to %v, so it reports success however the guard exits",
			expiryJobName, job.ContinueOnError)
	}
	if len(job.Env) != 0 {
		t.Errorf("the %s job defines env %v, and this test runs the step body with a fixed environment, so a body reading one of those values takes a different branch here than it does on the runner",
			expiryJobName, job.Env)
	}

	guard := workflowStep{}
	arguments := ""
	for _, step := range job.Steps {
		if !strings.Contains(step.Run, guardScript) {
			continue
		}
		if status, recorded := guardStepOutcome(t, step.Run, 1); status != 0 && recorded != "" {
			guard = step
			arguments = recorded
			break
		}
	}
	if guard.Run == "" {
		t.Fatalf("no step of the %s job both runs %s and exits non-zero when it refuses, so sign-publish would start and ship the expiring certificate\njob:\n%+v",
			expiryJobName, guardScript, job)
	}

	if guard.If != "" {
		t.Errorf("step %q is conditional on %q, so the job can report success without the guard having run",
			guard.Name, guard.If)
	}
	if guard.ContinueOnError != nil && guard.ContinueOnError != false {
		t.Errorf("step %q sets continue-on-error to %v, so its failure does not fail the job",
			guard.Name, guard.ContinueOnError)
	}
	if len(guard.Env) != 0 {
		t.Errorf("step %q defines env %v, and this test runs the body with a fixed environment, so a body reading one of those values takes a different branch here than it does on the runner",
			guard.Name, guard.Env)
	}
	if strings.Contains(guard.Run, "${{") {
		t.Errorf("step %q interpolates a workflow expression, which this test cannot evaluate, so what the body does on the runner is not what it does here\nrun:\n%s",
			guard.Name, guard.Run)
	}

	checked := false
	for _, argument := range strings.Fields(arguments) {
		if argument == guardCertificate {
			checked = true
		}
	}
	if !checked {
		t.Errorf("step %q ran the guard on %q rather than on %s, so the certificate the publish ships is not the one that is checked\nrun:\n%s",
			guard.Name, arguments, guardCertificate, guard.Run)
	}

	if accepted, _ := guardStepOutcome(t, guard.Run, 0); accepted != 0 {
		t.Errorf("step %q exits %d even though the guard accepted, so the publish can never proceed once the key ceremony has run\nrun:\n%s",
			guard.Name, accepted, guard.Run)
	}
}

func TestSignPublishCannotRunUntilTheGuardHasPassed(t *testing.T) {
	job := publishWorkflowJob(t, "sign-publish")

	if job.If != "" {
		t.Fatalf("sign-publish is conditional on %q, and a condition such as always() or !cancelled() starts a job even when a job named in its needs has failed",
			job.If)
	}

	if needed := jobNeeds(job); !slices.Contains(needed, expiryJobName) {
		t.Fatalf("sign-publish needs %v and not %s, so it would start while the guard is still failing and publish a certificate whose expiry no rpm host can be told about later",
			needed, expiryJobName)
	}
}

// TestSigningProviderIsCheckedBeforeTheApproval checks that the step proving
// the PKCS#11 provider loads runs unconditionally in a job outside the
// production environment, on the image sign-publish signs on, that
// sign-publish waits for that job, and that the bridge sign-publish signs
// through fetches the provider with the same script. Otherwise a runner image
// missing one of the provider's libraries is found only after the publish has
// been approved.
func TestSigningProviderIsCheckedBeforeTheApproval(t *testing.T) {
	provider := publishWorkflowJob(t, expiryJobName)
	sign := publishWorkflowJob(t, "sign-publish")

	if provider.Environment != nil {
		t.Errorf("%s runs in environment %v, so it waits for the same approval it is meant to come before",
			expiryJobName, provider.Environment)
	}
	if fmt.Sprint(provider.RunsOn) != fmt.Sprint(sign.RunsOn) {
		t.Errorf("%s runs on %v and sign-publish on %v, so the check proves nothing about the image that signs",
			expiryJobName, provider.RunsOn, sign.RunsOn)
	}
	if provider.If != "" {
		t.Errorf("the %s job is conditional on %q, so it can report success without the provider having been loaded",
			expiryJobName, provider.If)
	}
	if provider.ContinueOnError != nil && provider.ContinueOnError != false {
		t.Errorf("the %s job sets continue-on-error to %v, so a runner that cannot load the provider still lets sign-publish start",
			expiryJobName, provider.ContinueOnError)
	}

	index := slices.IndexFunc(provider.Steps, func(s workflowStep) bool { return strings.Contains(s.Run, providerScript) })
	if index < 0 {
		t.Errorf("no step of %s runs %s", expiryJobName, providerScript)
	} else {
		step := provider.Steps[index]
		if step.If != "" {
			t.Errorf("step %q is conditional on %q, so the job can report success without the provider having been loaded",
				step.Name, step.If)
		}
		if step.ContinueOnError != nil && step.ContinueOnError != false {
			t.Errorf("step %q sets continue-on-error to %v, so its failure does not fail the job",
				step.Name, step.ContinueOnError)
		}
	}

	if needed := jobNeeds(sign); !slices.Contains(needed, expiryJobName) {
		t.Errorf("sign-publish needs %v and not %s, so it can start on a runner that cannot load the provider",
			needed, expiryJobName)
	}

	if !runsCommand(t, bridgeScript, providerScript) {
		t.Errorf("no command in %s runs %s, so the job before the approval checks a different path from the one that signs",
			bridgeScript, providerScript)
	}
}

// runsCommand reports whether a line of the shell script at path, other than a
// comment, mentions command. A mention in a comment proves nothing about what
// the script runs.
func runsCommand(t *testing.T, path, command string) bool {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(script), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		if code, _, _ := strings.Cut(line, " #"); strings.Contains(code, command) {
			return true
		}
	}
	return false
}

// jobNeeds returns the jobs a job waits for, whether declared as one name or
// a list.
func jobNeeds(job workflowJob) []string {
	switch declared := job.Needs.(type) {
	case string:
		return []string{declared}
	case []any:
		needed := make([]string, 0, len(declared))
		for _, one := range declared {
			needed = append(needed, fmt.Sprint(one))
		}
		return needed
	}
	return nil
}

func TestPublishWorkflowCannotBeInvokedByAnotherWorkflow(t *testing.T) {
	var workflow struct {
		On any `yaml:"on"`
	}
	if err := yaml.Unmarshal(publishWorkflowContent(t), &workflow); err != nil {
		t.Fatalf("the publish workflow does not parse as YAML: %v", err)
	}

	var declared []string
	switch triggers := workflow.On.(type) {
	case map[string]any:
		for trigger := range triggers {
			declared = append(declared, trigger)
		}
	case []any:
		for _, trigger := range triggers {
			declared = append(declared, fmt.Sprint(trigger))
		}
	case string:
		declared = []string{triggers}
	default:
		t.Fatalf("the on block of the publish workflow is %T and not a trigger name, a list of trigger names or a mapping of them, so what starts the workflow cannot be read off the file: %+v",
			workflow.On, workflow.On)
	}
	sort.Strings(declared)

	if len(declared) == 1 && declared[0] == soleTrigger {
		return
	}

	t.Fatalf(`the publish workflow declares the triggers %v, and %s has to be the only one.
The trust policy of the AWS role the publish workflow assumes admits a token only when its job_workflow_ref claim equals dash0hq/dash0-packages/.github/workflows/publish.yml@refs/heads/main.
That claim names the workflow file in which the requesting job is defined, not the file that was dispatched, so a job that calls a reusable workflow presents the callee's file.
Adding workflow_call here therefore lets any workflow file in the repository drive the sign-publish job of the publish workflow, while the token still presents the publish workflow as its job_workflow_ref and both trust policy conditions still pass.
The trust policy would go on reading as pinned to one workflow while pinning nothing, and nothing would fail and nothing would be logged.
Widen the trust policy where the role is declared before widening this list, never the other way round.`,
		declared, soleTrigger)
}

func TestVerifyWorkflowTakesTheFingerprintFromTheCommittedFileAndNotFromItsCaller(t *testing.T) {
	workflow := verifyWorkflow(t)

	for name := range workflow.On.WorkflowCall.Inputs {
		if fingerprintInputNames.MatchString(name) {
			t.Errorf("the verify workflow declares the input %q, so its caller chooses what the published certificate is compared against, and a caller that passes the fingerprint its own signing step produced compares that run against itself",
				name)
		}
	}

	jobs := make([]string, 0, len(workflow.Jobs))
	for name := range workflow.Jobs {
		jobs = append(jobs, name)
	}
	sort.Strings(jobs)

	for _, name := range jobs {
		// A job that never reaches the published repository, such as the one
		// reading the pinned images, has nothing to compare.
		reaches := false
		for _, step := range workflow.Jobs[name].Steps {
			if strings.Contains(step.Run, "REPO_BASE_URL") {
				reaches = true
			}
		}
		if !reaches {
			continue
		}

		readers := 0
		for _, step := range workflow.Jobs[name].Steps {
			if !strings.Contains(step.Run, trustedFingerprintScript) {
				continue
			}
			readers++
			if step.If != "" {
				t.Errorf("step %q of the %s job is conditional on %q, so the job can pass without ever reading %s",
					step.Name, name, step.If, committedFingerprintFile)
			}
			if step.ContinueOnError != nil && step.ContinueOnError != false {
				t.Errorf("step %q of the %s job sets continue-on-error to %v, so a published certificate the repository does not trust would not fail the job",
					step.Name, name, step.ContinueOnError)
			}
		}
		if readers == 0 {
			t.Errorf("no step of the %s job runs %s, so what that job compares the published certificate against does not come from %s",
				name, trustedFingerprintScript, committedFingerprintFile)
		}
	}
}

func TestVerifyWorkflowEvaluatesNoExpressionThatCouldCarryAFingerprint(t *testing.T) {
	path := filepath.Join("..", "..", ".github", "workflows", verifyWorkflowFile)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the verify workflow is not where it is expected: %v", err)
	}

	for _, match := range workflowExpression.FindAllStringSubmatch(string(content), -1) {
		if namesAFingerprint.MatchString(match[1]) {
			t.Errorf("the verify workflow evaluates %s, and every expression it can evaluate is filled in by the run that calls it, so the published certificate would be compared against a value that run produced",
				strings.TrimSpace(match[0]))
		}
	}
}

func TestPublishWorkflowHandsTheVerifyWorkflowNoFingerprint(t *testing.T) {
	job := publishWorkflowJob(t, "verify")

	if !strings.Contains(job.Uses, verifyWorkflowFile) {
		t.Fatalf("the verify job of the publish workflow calls %q rather than %s, so this test is checking the wrong job",
			job.Uses, verifyWorkflowFile)
	}

	for key, value := range job.With {
		if fingerprintInputNames.MatchString(key) {
			t.Errorf("the publish workflow passes %s to the verify workflow, and the only fingerprint a publish run has at that point is the one its own signing step reported",
				key)
		}
		if given := fmt.Sprint(value); namesAFingerprint.MatchString(given) {
			t.Errorf("the publish workflow passes %s: %s to the verify workflow, which makes the verification depend on the run it is verifying",
				key, given)
		}
	}
}

func TestVerifyWorkflowRefusesAPublishedCertificateTheCommittedFileDoesNotName(t *testing.T) {
	bodies := map[string]string{
		"apt": comparisonFragment(t, "apt"),
		"rpm": comparisonFragment(t, "rpm"),
	}

	trusted := "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849"
	other := "DEADBEEF00112233445566778899AABBCCDDEEFF"
	subkey := "B0B022795035A1BCE15D9287765C691BC91AE376"

	for name, trial := range map[string]struct {
		printed   string
		exit      int
		published []publishedCertificate
		accepted  bool
	}{
		"the published certificate is the one the committed file names": {
			printed: trusted + "\n", published: []publishedCertificate{{primary: trusted}}, accepted: true,
		},
		"the committed file names it in the other case": {
			printed: strings.ToLower(trusted) + "\n", published: []publishedCertificate{{primary: trusted}}, accepted: true,
		},
		"a rotation overlap names the published certificate second": {
			printed: other + "\n" + trusted + "\n", published: []publishedCertificate{{primary: trusted}}, accepted: true,
		},
		"the published certificate carries a signing subkey as the real one does": {
			printed: trusted + "\n", published: []publishedCertificate{{primary: trusted, subkey: subkey}}, accepted: true,
		},
		"the published certificate is one the committed file does not name": {
			printed: trusted + "\n", published: []publishedCertificate{{primary: other}}, accepted: false,
		},
		"the committed file names only a subkey of the published certificate": {
			printed: subkey + "\n", published: []publishedCertificate{{primary: other, subkey: subkey}}, accepted: false,
		},
		"the committed file produced nothing": {
			printed: "", published: []publishedCertificate{{primary: trusted}}, accepted: false,
		},
		"the committed file produced a blank line and nothing else": {
			printed: "\n", published: []publishedCertificate{{primary: trusted}}, accepted: false,
		},
		"a blank line sits beside a fingerprint that is not the published one": {
			printed: "\n" + other + "\n", published: []publishedCertificate{{primary: trusted}}, accepted: false,
		},
		"the committed file was refused": {
			printed: "", exit: 1, published: []publishedCertificate{{primary: trusted}}, accepted: false,
		},
		"the published key file carries no certificate": {
			printed: trusted + "\n", published: nil, accepted: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, job := range []string{"apt", "rpm"} {
				t.Run(job, func(t *testing.T) {
					ran := trustStepOutcome(t, bodies[job], trial.printed, trial.exit, trial.published)
					if trial.accepted && ran.status != 0 {
						t.Errorf("the %s comparison exited %d, so a publish of the certificate %s names would be reported as untrusted\noutput:\n%s",
							job, ran.status, committedFingerprintFile, ran.output)
					}
					if !trial.accepted && ran.status == 0 {
						t.Errorf("the %s comparison exited 0, so the %s job would report green for a published certificate %s does not name\noutput:\n%s",
							job, job, committedFingerprintFile, ran.output)
					}
				})
			}
		})
	}
}

func TestEveryJobCarriesTheCommittedFingerprintsIntoTheContainer(t *testing.T) {
	for _, job := range []string{"apt", "rpm"} {
		t.Run(job, func(t *testing.T) {
			jobCarriesTheCommittedFingerprintsIntoTheContainer(t, job)
		})
	}
}

func jobCarriesTheCommittedFingerprintsIntoTheContainer(t *testing.T, job string) {
	t.Helper()

	workflow := verifyWorkflow(t)

	body := ""
	for _, step := range workflow.Jobs[job].Steps {
		if strings.Contains(step.Run, trustedFingerprintScript) {
			body = step.Run
			break
		}
	}
	if body == "" {
		t.Fatalf("no step of the %s job runs %s, so nothing carries what %s names into the container that compares against it",
			job, trustedFingerprintScript, committedFingerprintFile)
	}

	trusted := "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849"
	other := "DEADBEEF00112233445566778899AABBCCDDEEFF"

	for name, trial := range map[string]struct {
		printed string
		exit    int
		carried string
		reaches bool
	}{
		"the committed file names one certificate": {
			printed: trusted + "\n", carried: trusted, reaches: true,
		},
		"a rotation overlap names two": {
			printed: other + "\n" + trusted + "\n", carried: other + "\n" + trusted, reaches: true,
		},
		"the committed file was refused": {
			printed: "", exit: 1, reaches: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			ran := trustStepOutcome(t, body, trial.printed, trial.exit, nil)

			if !trial.reaches {
				if ran.status == 0 {
					t.Errorf("the step exited 0 after %s refused, so the %s job would report green without the container ever having compared anything\noutput:\n%s",
						job, trustedFingerprintScript, ran.output)
				}
				if ran.ranDocker {
					t.Errorf("the container was started after %s refused, so what it compared against came from somewhere other than %s\ncarried:\n%s",
						trustedFingerprintScript, committedFingerprintFile, ran.carried)
				}
				return
			}

			if ran.status != 0 {
				t.Fatalf("the step exited %d even though %s printed a fingerprint\noutput:\n%s",
					ran.status, trustedFingerprintScript, ran.output)
			}
			if !ran.ranDocker {
				t.Fatalf("the step never handed the container a %s, so the container would compare the published keyring against nothing\noutput:\n%s",
					arrivingList, ran.output)
			}
			if ran.carried != trial.carried {
				t.Errorf("the container was handed %q rather than the %q that %s printed, so it compares the published keyring against something else",
					ran.carried, trial.carried, trustedFingerprintScript)
			}
		})
	}
}

func comparisonFragment(t *testing.T, job string) string {
	t.Helper()

	workflow := verifyWorkflow(t)
	for _, step := range workflow.Jobs[job].Steps {
		if !strings.Contains(step.Run, trustedFingerprintScript) {
			continue
		}

		start := strings.Index(step.Run, containerOpener)
		end := strings.LastIndex(step.Run, "'")
		if start < 0 || end <= start+len(containerOpener) {
			t.Fatalf("step %q of the %s job does not hand a container a script delimited by %q, so this test cannot tell which of its lines the container runs\nrun:\n%s",
				step.Name, job, containerOpener, step.Run)
		}

		lines := strings.Split(step.Run[start+len(containerOpener):end], "\n")
		for i, line := range lines {
			if !strings.Contains(line, workDirectory) {
				continue
			}
			for _, earlier := range lines[:i] {
				for _, named := range []string{arrivingList, "trusted.fpr"} {
					if strings.Contains(earlier, named) {
						t.Fatalf("the container script of step %q of the %s job names %s at %q, above the %s this test cuts at, so that line decides something about the trusted list that this test never runs",
							step.Name, job, named, strings.TrimSpace(earlier), workDirectory)
					}
				}
			}
			last := -1
			for at, line := range lines {
				if at > i && strings.Contains(line, extractedList) {
					last = at
				}
			}
			if last < 0 {
				t.Fatalf("the container script of step %q of the %s job makes %s at %q and never reads %s below it, so this test cannot tell where its comparison ends",
					step.Name, job, workDirectory, strings.TrimSpace(lines[i]), extractedList)
			}
			return strings.Join(lines[i:last+1], "\n")
		}
		t.Fatalf("the container script of step %q of the %s job never runs %s, which is where its comparison of the published keyring against %s begins",
			step.Name, job, workDirectory, committedFingerprintFile)
	}

	t.Fatalf("no step of the %s job mentions %s, so nothing here executes the comparison that decides whether the published keyring is trusted",
		job, trustedFingerprintScript)
	return ""
}

type publishedCertificate struct {
	primary string
	subkey  string
}

type stepRun struct {
	status    int
	output    string
	carried   string
	ranDocker bool
}

func trustStepOutcome(t *testing.T, body string, printed string, scriptExit int, published []publishedCertificate) stepRun {
	t.Helper()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(trustedFingerprintScript)), 0o755); err != nil {
		t.Fatal(err)
	}
	trusted := filepath.Join(root, "trusted")
	if err := os.WriteFile(trusted, []byte(printed), 0o644); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/usr/bin/env bash\ncat %q\nexit %d\n", trusted, scriptExit)
	if err := os.WriteFile(filepath.Join(root, trustedFingerprintScript), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	stubs := filepath.Join(root, "stubs")
	if err := os.MkdirAll(stubs, 0o755); err != nil {
		t.Fatal(err)
	}
	curl := "#!/usr/bin/env bash\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = \"-o\" ]; then printf 'stand-in for a certificate\\n' > \"$2\"; fi\n  shift\ndone\n"
	if err := os.WriteFile(filepath.Join(stubs, "curl"), []byte(curl), 0o755); err != nil {
		t.Fatal(err)
	}
	colons := &strings.Builder{}
	for _, certificate := range published {
		fmt.Fprintf(colons, "pub:-:255:22:0000000000000000:::::::\nfpr:::::::::%s:\nuid:-::::::::Dash0 <packages@dash0.com>::::::::::0:\n",
			certificate.primary)
		if certificate.subkey != "" {
			fmt.Fprintf(colons, "sub:-:255:22:1111111111111111:::::::\nfpr:::::::::%s:\n", certificate.subkey)
		}
	}
	shown := filepath.Join(root, "show-keys")
	if err := os.WriteFile(shown, []byte(colons.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	gpg := fmt.Sprintf("#!/usr/bin/env bash\ncat %q\n", shown)
	if err := os.WriteFile(filepath.Join(stubs, "gpg"), []byte(gpg), 0o755); err != nil {
		t.Fatal(err)
	}
	carried := filepath.Join(root, "carried")
	docker := fmt.Sprintf("#!/usr/bin/env bash\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = \"-e\" ] && [ \"${2#%s=}\" != \"$2\" ]; then printf '%%s' \"${2#%s=}\" > %q; fi\n  shift\ndone\n",
		arrivingList, arrivingList, carried)
	if err := os.WriteFile(filepath.Join(stubs, "docker"), []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}

	step := filepath.Join(root, "step.sh")
	if err := os.WriteFile(step, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	run := exec.Command("bash", "--noprofile", "--norc", "-euo", "pipefail", step)
	run.Dir = root
	run.Env = []string{
		"PATH=" + stubs + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + root,
		"TMPDIR=" + root,
		"REPO_BASE_URL=https://packages.invalid",
		"TRUSTED_FPRS=" + printed,
		"IMAGE=" + matrixImage,
	}
	output, err := run.CombinedOutput()

	status := 0
	if err != nil {
		exited := &exec.ExitError{}
		if !errors.As(err, &exited) {
			t.Fatalf("the body of the comparison step could not be run: %v\noutput:\n%s", err, output)
		}
		status = exited.ExitCode()
	}

	given, err := os.ReadFile(carried)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return stepRun{
		status:    status,
		output:    string(output),
		carried:   string(given),
		ranDocker: err == nil,
	}
}

func verifyWorkflow(t *testing.T) calledWorkflow {
	t.Helper()

	var workflow calledWorkflow

	path := filepath.Join("..", "..", ".github", "workflows", verifyWorkflowFile)
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the verify workflow is not where it is expected: %v", err)
	}
	if err := yaml.Unmarshal(content, &workflow); err != nil {
		t.Fatalf("the verify workflow does not parse as YAML: %v", err)
	}
	if len(workflow.Jobs) == 0 {
		t.Fatal("the verify workflow declares no job at all")
	}
	return workflow
}

func guardStepOutcome(t *testing.T, body string, guardExit int) (int, string) {
	t.Helper()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(guardCertificate)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, guardCertificate), []byte("stand-in for a certificate\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	refusal := filepath.Join(root, "refusal")
	if err := os.WriteFile(refusal, []byte(guardRefusal+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	arguments := filepath.Join(root, "arguments")
	stub := fmt.Sprintf("#!/usr/bin/env bash\nprintf '%%s\\n' \"$*\" > %q\nif [ %d -ne 0 ]; then cat %q >&2; fi\nexit %d\n",
		arguments, guardExit, refusal, guardExit)
	if err := os.WriteFile(filepath.Join(root, guardScript), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	step := filepath.Join(root, "step.sh")
	if err := os.WriteFile(step, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	run := exec.Command("bash", "--noprofile", "--norc", "-e", step)
	run.Dir = root
	run.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + root,
		"GITHUB_WORKSPACE=" + root,
		"GITHUB_JOB=" + expiryJobName,
		"GITHUB_ENV=" + filepath.Join(root, "github-env"),
		"GITHUB_OUTPUT=" + filepath.Join(root, "github-output"),
		"GITHUB_STEP_SUMMARY=" + filepath.Join(root, "github-step-summary"),
	}
	output, err := run.CombinedOutput()

	status := 0
	if err != nil {
		exited := &exec.ExitError{}
		if !errors.As(err, &exited) {
			t.Fatalf("the body of the guard step could not be run: %v\noutput:\n%s", err, output)
		}
		status = exited.ExitCode()
	}

	recorded, err := os.ReadFile(arguments)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return status, strings.TrimSpace(string(recorded))
}

func publishWorkflowContent(t *testing.T) []byte {
	t.Helper()

	path := filepath.Join("..", "..", ".github", "workflows", "publish.yml")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the publish workflow is not where it is expected: %v", err)
	}
	return content
}

func publishWorkflowJob(t *testing.T, name string) workflowJob {
	t.Helper()

	var workflow struct {
		Jobs map[string]workflowJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(publishWorkflowContent(t), &workflow); err != nil {
		t.Fatalf("the publish workflow does not parse as YAML: %v", err)
	}

	job, declared := workflow.Jobs[name]
	if !declared {
		others := make([]string, 0, len(workflow.Jobs))
		for other := range workflow.Jobs {
			others = append(others, other)
		}
		sort.Strings(others)
		t.Fatalf("the publish workflow declares no job named %q, only %v", name, others)
	}
	return job
}
