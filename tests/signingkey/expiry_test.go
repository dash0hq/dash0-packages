// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package signingkey asserts the behaviour of repo/require-nonexpiring-signing-key.sh.
//
// Every certificate read here is generated here, so the suite says nothing
// about repo/keys/dash0.asc and keeps passing while that certificate still
// carries the expiry the key ceremony has yet to remove. The certificate in
// the repository is checked by the publish workflow instead, which is the only
// place where the answer has to change the outcome.
package signingkey

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type subkeySpec struct {
	algorithm string
	usage     string
	expiry    string
	revoked   bool
}

var signsForever = subkeySpec{algorithm: "ed25519", usage: "sign", expiry: "never"}

func TestSigningSubkeyWithoutExpiryIsAccepted(t *testing.T) {
	cert := generateCertificate(t, "never@invalid", "never", signsForever)

	stdout, stderr, err := runGuard(t, cert)
	if err != nil {
		t.Fatalf("a signing subkey that never expires was refused: %v\nstdout:\n%s\nstderr:\n%s",
			err, stdout, stderr)
	}
	if !strings.Contains(stdout, "no key that Dash0 package signatures depend on expires") {
		t.Errorf("the accepting run said nothing about what it accepted\nstdout:\n%s", stdout)
	}
}

func TestSigningSubkeyWithExpiryIsRefused(t *testing.T) {
	cert := generateCertificate(t, "expiring@invalid", "never",
		subkeySpec{algorithm: "ed25519", usage: "sign", expiry: "2y"})

	subkey := signingSubkey(t, cert, 0)

	stdout, stderr, err := runGuard(t, cert)
	if err == nil {
		t.Fatalf("a signing subkey that expires was accepted\nstdout:\n%s\nstderr:\n%s",
			stdout, stderr)
	}

	for _, want := range []string{subkey, "expires", "key ceremony"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the refusal does not mention %q, so the operator has to go and look it up\nstderr:\n%s",
				want, stderr)
		}
	}
}

func TestCertifyOnlyPrimaryWithExpiryIsRefused(t *testing.T) {
	cert := generateCertificate(t, "certify-only@invalid", "3y", signsForever)

	primary, _ := fingerprints(t, cert)

	stdout, stderr, err := runGuard(t, cert)
	if err == nil {
		t.Fatalf("a certificate whose certify-only primary key expires was accepted, and that expiry ends every signature the certificate ever makes\nstdout:\n%s\nstderr:\n%s",
			stdout, stderr)
	}
	if !strings.Contains(stderr, "primary key "+primary) {
		t.Errorf("the refusal does not name the primary key that expires\nstderr:\n%s", stderr)
	}
}

func TestSecondSigningSubkeyWithExpiryIsRefused(t *testing.T) {
	cert := generateCertificate(t, "two-subkeys@invalid", "never", signsForever,
		subkeySpec{algorithm: "ed25519", usage: "sign", expiry: "2y"})

	expiring := signingSubkey(t, cert, 1)

	stdout, stderr, err := runGuard(t, cert)
	if err == nil {
		t.Fatalf("an expiring signing subkey was accepted because a never-expiring one came first\nstdout:\n%s\nstderr:\n%s",
			stdout, stderr)
	}
	if !strings.Contains(stderr, expiring) {
		t.Errorf("the refusal does not name the second signing subkey\nstderr:\n%s", stderr)
	}
}

func TestRevokedExpiringSigningSubkeyIsAccepted(t *testing.T) {
	cert := generateCertificate(t, "revoked-subkey@invalid", "never", signsForever,
		subkeySpec{algorithm: "ed25519", usage: "sign", expiry: "2y", revoked: true})

	stdout, stderr, err := runGuard(t, cert)
	if err != nil {
		t.Fatalf("a revoked signing subkey blocked the publish, and no ceremony can repair a key that is already revoked: %v\nstdout:\n%s\nstderr:\n%s",
			err, stdout, stderr)
	}
}

func TestEncryptionOnlyCertificateIsRefused(t *testing.T) {
	cert := generateCertificate(t, "encrypt-only@invalid", "never",
		subkeySpec{algorithm: "cv25519", usage: "encr", expiry: "never"})

	stdout, stderr, err := runGuard(t, cert)
	if err == nil {
		t.Fatalf("a certificate with no signing key at all was accepted, which is a pass that proves nothing\nstdout:\n%s\nstderr:\n%s",
			stdout, stderr)
	}
	if !strings.Contains(stderr, "no signing-capable key") {
		t.Errorf("the refusal does not say the certificate has no signing key\nstderr:\n%s", stderr)
	}
}

func TestUnreadableCertificatesAreRefused(t *testing.T) {
	dir := t.TempDir()

	empty := filepath.Join(dir, "empty.asc")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	malformed := filepath.Join(dir, "malformed.asc")
	if err := os.WriteFile(malformed, []byte("this is not a certificate\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	truncated := filepath.Join(dir, "truncated.asc")
	armour := "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\nQUJD\n=abcd\n-----END PGP PUBLIC KEY BLOCK-----\n"
	if err := os.WriteFile(truncated, []byte(armour), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := map[string]string{
		"missing":   filepath.Join(dir, "does-not-exist.asc"),
		"empty":     empty,
		"malformed": malformed,
		"truncated": truncated,
	}

	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, err := runGuard(t, path)
			if err == nil {
				t.Fatalf("a %s certificate was accepted, so the guard passes without reading anything\nstdout:\n%s\nstderr:\n%s",
					name, stdout, stderr)
			}
			if !strings.Contains(stderr, "ERROR:") {
				t.Errorf("a %s certificate failed without saying why\nstderr:\n%s", name, stderr)
			}
		})
	}
}

func TestOneExpiringCertificateAmongSeveralIsRefused(t *testing.T) {
	good := generateCertificate(t, "overlap-good@invalid", "never", signsForever)
	expiring := generateCertificate(t, "overlap-expiring@invalid", "never",
		subkeySpec{algorithm: "ed25519", usage: "sign", expiry: "2y"})

	want := signingSubkey(t, expiring, 0)

	orders := map[string][]string{
		"expiring last":  {good, expiring},
		"expiring first": {expiring, good},
	}

	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, err := runGuard(t, order...)
			if err == nil {
				t.Fatalf("an expiring certificate was accepted when read %s\nstdout:\n%s\nstderr:\n%s",
					name, stdout, stderr)
			}
			if !strings.Contains(stderr, want) {
				t.Errorf("the refusal does not name the certificate that expires\nstderr:\n%s", stderr)
			}
		})
	}
}

func TestExpiringCertificateConcatenatedWithAGoodOneIsRefused(t *testing.T) {
	good := generateCertificate(t, "concat-good@invalid", "never", signsForever)
	expiring := generateCertificate(t, "concat-expiring@invalid", "never",
		subkeySpec{algorithm: "ed25519", usage: "sign", expiry: "2y"})

	want := signingSubkey(t, expiring, 0)

	orders := map[string][]string{
		"expiring last":  {good, expiring},
		"expiring first": {expiring, good},
	}

	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			var both strings.Builder
			for _, certificate := range order {
				armour, err := os.ReadFile(certificate)
				if err != nil {
					t.Fatal(err)
				}
				both.Write(armour)
			}

			path := filepath.Join(t.TempDir(), "overlap.asc")
			if err := os.WriteFile(path, []byte(both.String()), 0o644); err != nil {
				t.Fatal(err)
			}

			stdout, stderr, err := runGuard(t, path)
			if err == nil {
				t.Fatalf("one file holding both certificates was accepted with the expiring one %s, which is the shape repo/keys/dash0.asc takes during a rotation overlap\nstdout:\n%s\nstderr:\n%s",
					name, stdout, stderr)
			}
			if !strings.Contains(stderr, want) {
				t.Errorf("the refusal does not name the certificate that expires\nstderr:\n%s", stderr)
			}
		})
	}
}

func TestNoArgumentIsRefused(t *testing.T) {
	stdout, stderr, err := runGuard(t)
	if err == nil {
		t.Fatalf("the guard passed with no certificate to check\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if !strings.Contains(stderr, "usage:") {
		t.Errorf("a run with no argument does not say how to call the script\nstderr:\n%s", stderr)
	}
}

func runGuard(t *testing.T, certificates ...string) (string, string, error) {
	t.Helper()

	script := filepath.Join("..", "..", "repo", "require-nonexpiring-signing-key.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("the script under test is not where it is expected: %v", err)
	}

	cmd := exec.Command("bash", append([]string{script}, certificates...)...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func generateCertificate(t *testing.T, uid, primaryExpiry string, subkeys ...subkeySpec) string {
	t.Helper()

	home := throwawayGNUPGHOME(t)

	gpg(t, home, "generating the primary key",
		"--batch", "--quiet", "--passphrase", "",
		"--quick-generate-key", "Dash0 Guard Fixture <"+uid+">", "ed25519", "cert", primaryExpiry)

	primary := ""
	listing := gpg(t, home, "listing the generated key",
		"--batch", "--with-colons", "--fixed-list-mode", "--list-keys")
	scanner := bufio.NewScanner(strings.NewReader(listing))
	for scanner.Scan() {
		if fields := strings.Split(scanner.Text(), ":"); fields[0] == "fpr" {
			primary = fields[9]
			break
		}
	}
	if primary == "" {
		t.Fatalf("no fingerprint in the listing of the generated key:\n%s", listing)
	}

	for _, spec := range subkeys {
		gpg(t, home, "adding a subkey",
			"--batch", "--quiet", "--passphrase", "",
			"--quick-add-key", primary, spec.algorithm, spec.usage, spec.expiry)
	}

	for position, spec := range subkeys {
		if !spec.revoked {
			continue
		}
		revoke := exec.Command("gpg", "--batch", "--yes", "--passphrase", "",
			"--pinentry-mode", "loopback", "--command-fd", "0", "--edit-key", primary)
		revoke.Env = append(os.Environ(), "GNUPGHOME="+home)
		revoke.Stdin = strings.NewReader(fmt.Sprintf("key %d\nrevkey\ny\n1\n\ny\nsave\n", position+1))
		if out, err := revoke.CombinedOutput(); err != nil {
			t.Fatalf("revoking subkey %d failed: %v\n%s", position+1, err, out)
		}
	}

	armour := gpg(t, home, "exporting the certificate",
		"--batch", "--quiet", "--armor", "--export", primary)

	path := filepath.Join(t.TempDir(), strings.ReplaceAll(uid, "@", "-at-")+".asc")
	if err := os.WriteFile(path, []byte(armour), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func signingSubkey(t *testing.T, certificate string, position int) string {
	t.Helper()

	_, subkeys := fingerprints(t, certificate)
	if position >= len(subkeys) {
		t.Fatalf("the certificate carries %d signing subkeys, so there is no subkey %d to assert on, and asserting on an empty fingerprint asserts nothing",
			len(subkeys), position)
	}
	return subkeys[position]
}

func fingerprints(t *testing.T, certificate string) (primary string, signingSubkeys []string) {
	t.Helper()

	home := throwawayGNUPGHOME(t)
	gpg(t, home, "importing the certificate",
		"--batch", "--quiet", "--no-autostart", "--import", certificate)
	listing := gpg(t, home, "listing the imported certificate",
		"--batch", "--no-autostart", "--with-colons", "--fixed-list-mode", "--list-keys")

	wants := ""
	scanner := bufio.NewScanner(strings.NewReader(listing))
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), ":")
		switch fields[0] {
		case "pub":
			wants = "primary"
		case "sub":
			wants = ""
			if strings.Contains(fields[11], "s") {
				wants = "signing subkey"
			}
		case "fpr":
			switch wants {
			case "primary":
				primary = fields[9]
			case "signing subkey":
				signingSubkeys = append(signingSubkeys, fields[9])
			}
			wants = ""
		}
	}
	if primary == "" {
		t.Fatalf("no primary key in the listing:\n%s", listing)
	}
	return primary, signingSubkeys
}

func throwawayGNUPGHOME(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("gpg"); err != nil {
		t.Fatalf("gpg is not on PATH, so the guard under test cannot be exercised: %v", err)
	}

	home := filepath.Join(t.TempDir(), "gnupg")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		kill := exec.Command("gpgconf", "--kill", "all")
		kill.Env = append(os.Environ(), "GNUPGHOME="+home)
		_ = kill.Run()
	})
	return home
}

func gpg(t *testing.T, home, what string, args ...string) string {
	t.Helper()

	cmd := exec.Command("gpg", args...)
	cmd.Env = append(os.Environ(), "GNUPGHOME="+home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", what, err, out)
	}
	return string(out)
}
