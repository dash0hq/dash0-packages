// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package signingkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const committedFingerprintFile = "repo/keys/EXPECTED_FPR"

var fingerprintLine = regexp.MustCompile(`^[0-9A-F]{40}$`)

func TestTrustedFingerprintsPrintsEveryFingerprintTheFileNames(t *testing.T) {
	outgoing := "DEADBEEF00112233445566778899AABBCCDDEEFF"
	incoming := "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849"

	stdout, stderr, err := runTrustedFingerprints(t, outgoing+"\n"+incoming+"\n")
	if err != nil {
		t.Fatalf("a rotation overlap naming two certificates was refused: %v\nstderr:\n%s", err, stderr)
	}

	if got := printedFingerprints(stdout); len(got) != 2 || got[0] != outgoing || got[1] != incoming {
		t.Errorf("printed %v rather than both of %s and %s, so a publish during a rotation overlap would be checked against one certificate only",
			got, outgoing, incoming)
	}
}

func TestTrustedFingerprintsIgnoresCommentsBlankLinesAndWhitespace(t *testing.T) {
	fingerprint := "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849"
	file := "# the certificate from the key ceremony\n\n  " + fingerprint + "  \t\n\n# nothing after this\n"

	stdout, stderr, err := runTrustedFingerprints(t, file)
	if err != nil {
		t.Fatalf("a file carrying comments and blank lines was refused: %v\nstderr:\n%s", err, stderr)
	}

	if got := printedFingerprints(stdout); len(got) != 1 || got[0] != fingerprint {
		t.Errorf("printed %v rather than just %s, so a comment or a stray space would be compared against a published fingerprint",
			got, fingerprint)
	}
}

func TestTrustedFingerprintsUppercasesWhatItPrints(t *testing.T) {
	stdout, stderr, err := runTrustedFingerprints(t, "8c3cc81a3d0762f690e85bc37bdf8b3c41e4a849\n")
	if err != nil {
		t.Fatalf("a lowercase fingerprint was refused: %v\nstderr:\n%s", err, stderr)
	}

	got := printedFingerprints(stdout)
	if len(got) != 1 || got[0] != "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849" {
		t.Errorf("printed %v, so the case written into %s would decide whether a case-sensitive comparison matches",
			got, committedFingerprintFile)
	}
}

func TestTrustedFingerprintsRefusesALineThatIsNotAFingerprint(t *testing.T) {
	stdout, stderr, err := runTrustedFingerprints(t, "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849\n0x8C3CC81A\n")
	if err == nil {
		t.Fatalf("a line that is not 40 hexadecimal characters was accepted, so it would be used as the value a published fingerprint is compared against\nstdout:\n%s",
			stdout)
	}

	for _, want := range []string{"40 hexadecimal characters", "0X8C3CC81A"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the refusal does not mention %q, so the operator has to go and find the offending line\nstderr:\n%s",
				want, stderr)
		}
	}
}

func TestTrustedFingerprintsRefusesAFileThatNamesNoFingerprint(t *testing.T) {
	stdout, stderr, err := runTrustedFingerprints(t, "# every line is a comment\n\n")
	if err == nil {
		t.Fatalf("a file naming no fingerprint was accepted, so a verification step would compare a published fingerprint against nothing and pass\nstdout:\n%s",
			stdout)
	}
	if !strings.Contains(stderr, "names no fingerprint") {
		t.Errorf("the refusal does not say that the file names no fingerprint\nstderr:\n%s", stderr)
	}
}

func TestTrustedFingerprintsRefusesAMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "EXPECTED_FPR")

	stdout, stderr, err := runScript(t, "repo/trusted-fingerprints.sh", missing)
	if err == nil {
		t.Fatalf("a missing file was accepted, so a checkout without it would verify against an empty list\nstdout:\n%s",
			stdout)
	}
	if !strings.Contains(stderr, missing) {
		t.Errorf("the refusal does not name the file it looked for\nstderr:\n%s", stderr)
	}
	if !strings.Contains(stderr, "not found") {
		t.Errorf("the refusal does not say the file is absent, so it reads like a file that is there and cannot be read\nstderr:\n%s", stderr)
	}
}

func TestTrustedFingerprintsRefusesAFileItCannotReadWithoutBlamingItsContents(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode 000 file, so there is no unreadable file to refuse")
	}

	unreadable := filepath.Join(t.TempDir(), "EXPECTED_FPR")
	if err := os.WriteFile(unreadable, []byte("8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849\n"), 0o000); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := runScript(t, "repo/trusted-fingerprints.sh", unreadable)
	if err == nil {
		t.Fatalf("a file that cannot be read was accepted, so a verification step would compare a published fingerprint against nothing and pass\nstdout:\n%s",
			stdout)
	}
	if !strings.Contains(stderr, unreadable) {
		t.Errorf("the refusal does not name the file it could not read\nstderr:\n%s", stderr)
	}
	if strings.Contains(stderr, "names no fingerprint") {
		t.Errorf("the refusal blames the contents of a file it never read, so an operator would go looking for a missing fingerprint rather than for the permissions\nstderr:\n%s",
			stderr)
	}
	if strings.Contains(stderr, "not found") {
		t.Errorf("the refusal says the file is absent when it is there and unreadable, so an operator would go looking for a checkout that did not happen\nstderr:\n%s",
			stderr)
	}
}

func TestTrustedFingerprintsReadsTheCommittedFileWhenGivenNoOther(t *testing.T) {
	stdout, stderr, err := runScript(t, "repo/trusted-fingerprints.sh", "")
	if err != nil {
		t.Fatalf("%s, which the publish and the verification both read, was refused: %v\nstderr:\n%s",
			committedFingerprintFile, err, stderr)
	}

	got := printedFingerprints(stdout)
	if len(got) == 0 {
		t.Fatalf("%s produced no fingerprint", committedFingerprintFile)
	}
	for _, fingerprint := range got {
		if !fingerprintLine.MatchString(fingerprint) {
			t.Errorf("%s produced %q, which is not an uppercase 40 character fingerprint",
				committedFingerprintFile, fingerprint)
		}
	}
}

func TestKmsGpgSetupRefusesWhatTrustedFingerprintsRefuses(t *testing.T) {
	root := t.TempDir()
	certificate := filepath.Join(root, "dash0.asc")
	if err := os.WriteFile(certificate, []byte("stand-in for a certificate\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, refusal := range map[string]struct {
		content string
		said    string
	}{
		"a file that names no fingerprint": {
			content: "# every line is a comment\n",
			said:    "names no fingerprint",
		},
		"a line that is not a fingerprint": {
			content: "0x8C3CC81A\n",
			said:    "40 hexadecimal characters",
		},
		"a fingerprint one character too short": {
			content: "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A84\n",
			said:    "40 hexadecimal characters",
		},
		"a fingerprint one character too long": {
			content: "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A8499\n",
			said:    "40 hexadecimal characters",
		},
		"two fingerprints of which one is broken": {
			content: "8C3CC81A3D0762F690E85BC37BDF8B3C41E4A849\nZZZZ\n",
			said:    "40 hexadecimal characters",
		},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "EXPECTED_FPR")
			if err := os.WriteFile(file, []byte(refusal.content), 0o644); err != nil {
				t.Fatal(err)
			}

			command := exec.Command("bash", filepath.Join("..", "..", "repo", "kms-gpg-setup.sh"))
			command.Env = append(os.Environ(), "FPR_FILE="+file, "CERT_FILE="+certificate)
			output, err := command.CombinedOutput()
			if err == nil {
				t.Fatalf("kms-gpg-setup.sh accepted %s, so the publish would sign before anything had read %s\noutput:\n%s",
					name, committedFingerprintFile, output)
			}

			for _, want := range []string{refusal.said, file} {
				if !strings.Contains(string(output), want) {
					t.Errorf("kms-gpg-setup.sh refused %s without mentioning %q, so it refused for some other reason than the fingerprint file\noutput:\n%s",
						name, want, output)
				}
			}
			if strings.Contains(string(output), "KMS_KEY_ID") {
				t.Errorf("kms-gpg-setup.sh reached the KMS bridge with %s, so the fingerprint file is read after the key is reachable rather than before\noutput:\n%s",
					name, output)
			}
		})
	}
}

func printedFingerprints(stdout string) []string {
	var printed []string
	for _, line := range strings.Split(stdout, "\n") {
		if line != "" {
			printed = append(printed, line)
		}
	}
	return printed
}

func runTrustedFingerprints(t *testing.T, content string) (string, string, error) {
	t.Helper()

	file := filepath.Join(t.TempDir(), "EXPECTED_FPR")
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return runScript(t, "repo/trusted-fingerprints.sh", file)
}

func runScript(t *testing.T, script string, fingerprintFile string) (string, string, error) {
	t.Helper()

	command := exec.Command("bash", filepath.Join("..", "..", filepath.FromSlash(script)))
	command.Env = os.Environ()
	if fingerprintFile != "" {
		command.Env = append(command.Env, "FPR_FILE="+fingerprintFile)
	}

	stdout := &strings.Builder{}
	stderr := &strings.Builder{}
	command.Stdout = stdout
	command.Stderr = stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}
