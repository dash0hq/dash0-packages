// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

func keyringConfig() builder.Config {
	return builder.Config{PackagingDir: filepath.Join("..", "..", "packaging")}
}

// expectedFingerprints reads repo/keys/EXPECTED_FPR, which names one
// fingerprint per line so a rotation overlap can list the outgoing and the
// incoming certificate together.
func expectedFingerprints(t *testing.T, cfg builder.Config) []string {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(filepath.Dir(cfg.PackagingDir), "repo", "keys", "EXPECTED_FPR"))
	if err != nil {
		t.Fatalf("reading EXPECTED_FPR: %v", err)
	}

	var fingerprints []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			fingerprints = append(fingerprints, line)
		}
	}
	if len(fingerprints) == 0 {
		t.Fatal("EXPECTED_FPR names no fingerprint")
	}
	return fingerprints
}

// The README is installed beside the certificate and states the fingerprint a
// user compares by hand. Nothing else ties that text to the certificate, so a
// rotation that updates EXPECTED_FPR and forgets the README would ship
// documentation the package itself contradicts.
func TestKeyringReadmeNamesEveryExpectedFingerprint(t *testing.T) {
	cfg := keyringConfig()

	readme, err := os.ReadFile(filepath.Join(commonDir(cfg, keyringName), "README.md"))
	if err != nil {
		t.Fatalf("reading the keyring README: %v", err)
	}

	want := expectedFingerprints(t, cfg)
	for i, fingerprint := range want {
		want[i] = strings.ToUpper(fingerprint)
		if !strings.Contains(string(readme), want[i]) {
			t.Errorf("the README does not name the fingerprint %s from EXPECTED_FPR", fingerprint)
		}
	}

	for _, named := range regexp.MustCompile(`[0-9A-F]{40}`).FindAllString(string(readme), -1) {
		if !slices.Contains(want, named) {
			t.Errorf("the README names the fingerprint %s, which is not in EXPECTED_FPR", named)
		}
	}
}

func TestKeyringReadmeNamesTheInstalledPaths(t *testing.T) {
	cfg := keyringConfig()

	readme, err := os.ReadFile(filepath.Join(commonDir(cfg, keyringName), "README.md"))
	if err != nil {
		t.Fatalf("reading the keyring README: %v", err)
	}

	for _, required := range []string{
		"Signed-By: " + keyringAptPath,
		"gpgkey=file://" + keyringRpmPath,
		keyringAptSourcesPath,
		keyringRpmRepoPath,
		keyringDocPath,
	} {
		if !strings.Contains(string(readme), required) {
			t.Errorf("the README does not contain %q, so what it tells a reader to write "+
				"does not match what the package installs", required)
		}
	}
}

func TestKeyringStagesBothSettledPaths(t *testing.T) {
	contents, cleanup, err := keyringContents(keyringConfig())
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatalf("keyringContents: %v", err)
	}

	staged := map[string]string{}
	for _, c := range contents {
		staged[c.Destination] = c.Source
	}

	for _, want := range []string{
		keyringAptPath, keyringRpmPath,
		keyringAptSourcesPath, keyringRpmRepoPath,
		keyringDocPath,
	} {
		if _, ok := staged[want]; !ok {
			t.Errorf("no file staged at %s, got %v", want, staged)
		}
	}
	if len(contents) != 5 {
		t.Errorf("staged %d files, want exactly 5", len(contents))
	}
}

// The repository definitions are the whole point of shipping configuration in
// a trust-root package: a definition that outlives the certificate it names
// leaves an apt host unable to update. Each one has to name the path this
// package actually installs the certificate at, and the rename of that path is
// exactly the change that would silently break the pairing.
func TestKeyringDefinitionsNameTheInstalledCertificates(t *testing.T) {
	contents, cleanup, err := keyringContents(keyringConfig())
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatalf("keyringContents: %v", err)
	}

	staged := map[string]string{}
	for _, c := range contents {
		staged[c.Destination] = c.Source
	}

	for destination, required := range map[string]string{
		keyringAptSourcesPath: "Signed-By: " + keyringAptPath,
		keyringRpmRepoPath:    "gpgkey=file://" + keyringRpmPath,
	} {
		definition, err := os.ReadFile(staged[destination])
		if err != nil {
			t.Fatalf("reading the staged %s: %v", destination, err)
		}
		if !strings.Contains(string(definition), required) {
			t.Errorf("%s does not contain %q, so it names a certificate this package "+
				"does not install", destination, required)
		}
	}
}

// A reader who has not installed the package yet copies these files out of the
// README by hand, so the blocks it quotes have to be the files themselves and
// not a paraphrase that has drifted from them.
func TestKeyringReadmeQuotesTheDefinitionsVerbatim(t *testing.T) {
	cfg := keyringConfig()

	readme, err := os.ReadFile(filepath.Join(commonDir(cfg, keyringName), "README.md"))
	if err != nil {
		t.Fatalf("reading the keyring README: %v", err)
	}

	for _, name := range []string{keyringAptSourcesName, keyringRpmRepoName} {
		definition, err := os.ReadFile(filepath.Join(commonDir(cfg, keyringName), name))
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		if !bytes.Contains(readme, definition) {
			t.Errorf("the README does not quote %s verbatim, so a reader copying the "+
				"block out of it writes a different file from the one the package installs",
				name)
		}
	}
}

// The encodings are not interchangeable: apt dispatches on the file extension,
// so a .gpg path holding armoured bytes fails verification with NO_PUBKEY, and
// rpm --import rejects anything but the armoured form.
func TestKeyringEncodesEachPathForItsPackageManager(t *testing.T) {
	cfg := keyringConfig()
	contents, cleanup, err := keyringContents(cfg)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatalf("keyringContents: %v", err)
	}

	staged := map[string]string{}
	for _, c := range contents {
		staged[c.Destination] = c.Source
	}

	apt, err := os.ReadFile(staged[keyringAptPath])
	if err != nil {
		t.Fatalf("reading the staged apt keyring: %v", err)
	}
	if bytes.HasPrefix(apt, []byte("-----BEGIN")) {
		t.Errorf("%s is armoured; apt reads a .gpg path as dearmored", keyringAptPath)
	}

	rpm, err := os.ReadFile(staged[keyringRpmPath])
	if err != nil {
		t.Fatalf("reading the staged rpm keyring: %v", err)
	}
	if !bytes.HasPrefix(rpm, []byte("-----BEGIN "+keyringBlockType+"-----")) {
		t.Errorf("%s is not armoured; rpm --import accepts only the armoured form", keyringRpmPath)
	}

	committed, err := os.ReadFile(certificatePath(cfg))
	if err != nil {
		t.Fatalf("reading the committed certificate: %v", err)
	}
	if !bytes.Equal(rpm, committed) {
		t.Errorf("the staged rpm keyring is not the committed certificate byte for byte")
	}
}

// Both staged files must carry exactly the certificates the repository commits,
// and the fingerprints are what tie them to it. EXPECTED_FPR holds one per line,
// so a rotation overlap that publishes the outgoing and incoming certificates
// together is expressed by adding a line rather than by rewriting this test.
func TestKeyringStagesTheExpectedFingerprint(t *testing.T) {
	cfg := keyringConfig()
	contents, cleanup, err := keyringContents(cfg)
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatalf("keyringContents: %v", err)
	}

	want := expectedFingerprints(t, cfg)
	for i := range want {
		want[i] = strings.ToLower(want[i])
	}
	slices.Sort(want)

	for _, c := range contents {
		if c.Destination != keyringAptPath && c.Destination != keyringRpmPath {
			continue
		}

		data, err := os.ReadFile(c.Source)
		if err != nil {
			t.Fatalf("reading %s: %v", c.Destination, err)
		}

		var entities openpgp.EntityList
		if bytes.HasPrefix(data, []byte("-----BEGIN")) {
			for i, armoured := range armourBlocks(data) {
				block, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(armoured))
				if err != nil {
					t.Fatalf("parsing block %d of %s: %v", i, c.Destination, err)
				}
				entities = append(entities, block...)
			}
		} else {
			entities, err = openpgp.ReadKeyRing(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("parsing %s: %v", c.Destination, err)
			}
		}

		var got []string
		for _, entity := range entities {
			got = append(got, hex.EncodeToString(entity.PrimaryKey.Fingerprint))
		}
		slices.Sort(got)

		if !slices.Equal(got, want) {
			t.Errorf("%s carries fingerprints %v, want exactly %v", c.Destination, got, want)
		}
	}
}

// The doc comment on Keyring and the README installed on every host both say
// this package runs nothing at install time. A trust root is the last package
// that should gain a root-run scriptlet without anyone noticing.
func TestKeyringRunsNothingAtInstallOrRemoval(t *testing.T) {
	if Keyring.PostInstall != "" {
		t.Errorf("PostInstall = %q, want none", Keyring.PostInstall)
	}
	if Keyring.PreRemove != "" {
		t.Errorf("PreRemove = %q, want none", Keyring.PreRemove)
	}
}

func TestWriteDearmoredRejectsAnUnarmouredInput(t *testing.T) {
	for name, content := range map[string]string{
		"no armour header":  "not an armoured block\n",
		"an empty file":     "",
		"only a begin line": "-----BEGIN " + keyringBlockType + "-----\n",
		"a block with no body": "-----BEGIN " + keyringBlockType + "-----\n\n" +
			"-----END " + keyringBlockType + "-----\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in.asc")
			if err := os.WriteFile(src, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := writeDearmored(src, filepath.Join(dir, "out.gpg")); err == nil {
				t.Error("writeDearmored accepted it")
			}
		})
	}
}

// The checksum is only a check if it is found under the same rule the decoder
// stopped at. go-crypto trims whitespace from each line, takes the first line
// that is five characters beginning with '=', and stops at the END marker, so a
// trailer padded with a space, a lookalike line after the block, or a second
// trailer must all be read the way go-crypto reads them.
func TestWriteDearmoredReadsTheTrailerAsTheDecoderDoes(t *testing.T) {
	cfg := keyringConfig()
	committed, err := os.ReadFile(certificatePath(cfg))
	if err != nil {
		t.Fatal(err)
	}

	corrupt := func(in []byte) []byte {
		lines := bytes.Split(append([]byte(nil), in...), []byte("\n"))
		for i, line := range lines {
			if len(line) == 64 && !bytes.HasPrefix(line, []byte("-----")) {
				if line[10] == 'Z' {
					lines[i][10] = 'Y'
				} else {
					lines[i][10] = 'Z'
				}
				return bytes.Join(lines, []byte("\n"))
			}
		}
		t.Fatal("no base64 body line to corrupt")
		return nil
	}
	dropTrailer := func(in []byte) []byte {
		lines := bytes.Split(append([]byte(nil), in...), []byte("\n"))
		for i, line := range lines {
			if len(line) == 5 && line[0] == '=' {
				return bytes.Join(append(lines[:i:i], lines[i+1:]...), []byte("\n"))
			}
		}
		t.Fatal("no trailer line to drop")
		return nil
	}
	padTrailer := func(in []byte, pad string) []byte {
		lines := bytes.Split(append([]byte(nil), in...), []byte("\n"))
		for i, line := range lines {
			if len(line) == 5 && line[0] == '=' {
				lines[i] = append(append([]byte(nil), line...), []byte(pad)...)
				return bytes.Join(lines, []byte("\n"))
			}
		}
		t.Fatal("no trailer line to pad")
		return nil
	}

	for name, tc := range map[string]struct {
		content   []byte
		wantError bool
	}{
		"a corrupt body under a trailer padded with a space": {
			content: padTrailer(corrupt(committed), " "), wantError: true,
		},
		"a sound body under a trailer padded with a space": {
			content: padTrailer(committed, " "), wantError: false,
		},
		// The trailer is optional, so this block has none. The lookalike sits
		// after the end marker, where the scan must never reach it.
		"no trailer, and a lookalike after the end marker": {
			content: append(dropTrailer(committed), []byte("=abcd\n")...), wantError: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in.asc")
			if err := os.WriteFile(src, tc.content, 0o644); err != nil {
				t.Fatal(err)
			}
			err := writeDearmored(src, filepath.Join(dir, "out.gpg"))
			if tc.wantError && err == nil {
				t.Error("writeDearmored accepted a corrupt block")
			}
			if !tc.wantError && err != nil {
				t.Errorf("writeDearmored rejected a sound block: %v", err)
			}
		})
	}
}

// armourBlock encodes body as one armoured block of the given type, with the
// trailing newline a file built by concatenation would carry.
func armourBlock(t *testing.T, blockType string, body []byte) []byte {
	t.Helper()

	var out bytes.Buffer
	writer, err := armor.Encode(&out, blockType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	out.WriteString("\n")
	return out.Bytes()
}

// An overlap period during a key rotation publishes the outgoing and incoming
// certificates in one file. Decoding only the first would stage an apt keyring
// missing a certificate the rpm one carries, and apt would report NO_PUBKEY for
// packages the rpm side verifies.
//
// The lengths are swept because armor.Decode reads ahead past the block it
// returns: decoding a second block from the same reader works or does not
// depending on where the first block happens to end, so one fixture of one
// length proves nothing.
func TestWriteDearmoredKeepsEveryCertificateInTheFile(t *testing.T) {
	dir := t.TempDir()

	for size := 1; size <= 200; size++ {
		body := bytes.Repeat([]byte{byte(size % 251)}, size)
		block := armourBlock(t, keyringBlockType, body)

		src := filepath.Join(dir, fmt.Sprintf("pair-%d.asc", size))
		if err := os.WriteFile(src, append(append([]byte(nil), block...), block...), 0o644); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, fmt.Sprintf("pair-%d.gpg", size))
		if err := writeDearmored(src, dst); err != nil {
			t.Fatalf("body size %d: writeDearmored: %v", size, err)
		}

		got, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		if want := append(append([]byte(nil), body...), body...); !bytes.Equal(got, want) {
			t.Fatalf("body size %d: decoded %d bytes, want the %d of both blocks",
				size, len(got), len(want))
		}
	}
}

// gpg is the reference for what apt will read, so the output is compared
// against it rather than against another go-crypto call. Inputs that gpg reads
// must produce identical bytes; inputs gpg refuses must fail the build.
func TestWriteDearmoredAgreesWithGpg(t *testing.T) {
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg is not on PATH")
	}

	cfg := keyringConfig()
	committed, err := os.ReadFile(certificatePath(cfg))
	if err != nil {
		t.Fatal(err)
	}

	corrupted := append([]byte(nil), committed...)
	lines := bytes.Split(corrupted, []byte("\n"))
	body := lines[len(lines)/2]
	if body[len(body)/2] == 'Z' {
		body[len(body)/2] = 'Y'
	} else {
		body[len(body)/2] = 'Z'
	}
	corrupted = bytes.Join(lines, []byte("\n"))

	for name, content := range map[string][]byte{
		"the committed certificate": committed,
		"the certificate twice":     append(append([]byte(nil), committed...), committed...),
		"a preamble before it": append(
			[]byte("This file holds a -----BEGIN PGP PUBLIC KEY BLOCK----- block\n\n"), committed...),
		"prose after it": append(append([]byte(nil), committed...),
			[]byte("\nsee -----BEGIN PGP PUBLIC KEY BLOCK----- above\n")...),
		"a corrupted base64 body": corrupted,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in.asc")
			if err := os.WriteFile(src, content, 0o644); err != nil {
				t.Fatal(err)
			}

			reference := filepath.Join(dir, "gpg.gpg")
			gpgErr := exec.Command(gpg, "--dearmor", "--output", reference, src).Run()

			mine := filepath.Join(dir, "mine.gpg")
			myErr := writeDearmored(src, mine)

			if gpgErr != nil {
				if myErr == nil {
					t.Fatalf("gpg --dearmor refused this input (%v) but writeDearmored accepted it", gpgErr)
				}
				return
			}
			if myErr != nil {
				t.Fatalf("gpg --dearmor accepted this input but writeDearmored refused it: %v", myErr)
			}

			want, err := os.ReadFile(reference)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(mine)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("writeDearmored produced %d bytes, gpg --dearmor produced %d, and they differ",
					len(got), len(want))
			}
		})
	}
}

// go-crypto decodes armour without checking its CRC24 trailer, so a single
// flipped base64 character would otherwise be packaged as a valid keyring.
func TestWriteDearmoredRejectsACorruptedBody(t *testing.T) {
	cfg := keyringConfig()
	committed, err := os.ReadFile(certificatePath(cfg))
	if err != nil {
		t.Fatal(err)
	}

	lines := bytes.Split(committed, []byte("\n"))
	flipped := 0
	for i, line := range lines {
		if len(line) != 64 || bytes.HasPrefix(line, []byte("-----")) {
			continue
		}
		for column := range line {
			corrupted := make([][]byte, len(lines))
			for j := range lines {
				corrupted[j] = append([]byte(nil), lines[j]...)
			}
			if corrupted[i][column] == 'Z' {
				corrupted[i][column] = 'Y'
			} else {
				corrupted[i][column] = 'Z'
			}

			dir := t.TempDir()
			src := filepath.Join(dir, "corrupt.asc")
			if err := os.WriteFile(src, bytes.Join(corrupted, []byte("\n")), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := writeDearmored(src, filepath.Join(dir, "out.gpg")); err == nil {
				t.Fatalf("line %d column %d corrupted, but writeDearmored accepted it", i+1, column+1)
			}
			flipped++
			if flipped >= 64 {
				return
			}
		}
	}
	if flipped == 0 {
		t.Fatal("no base64 body line was found to corrupt")
	}
}

// Known values for the checksum an armour trailer carries, taken by running
// gpg --enarmor over each input and reading the =XXXX line it writes.
func TestCrc24(t *testing.T) {
	for input, want := range map[string]uint32{
		"":      0xb704ce,
		"a":     0xf25713,
		"abc":   0xba1c7b,
		"hello": 0x47f58a,
	} {
		if got := crc24([]byte(input)); got != want {
			t.Errorf("crc24(%q) = %#06x, want %#06x", input, got, want)
		}
	}
}

// A block of any other type in the certificate file is a key-ceremony mistake.
// Copying it through would ship it inside every package, so it must fail the
// build wherever in the file it sits.
func TestWriteDearmoredRejectsABlockThatIsNotAPublicKey(t *testing.T) {
	cfg := keyringConfig()
	committed, err := os.ReadFile(certificatePath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	private := armourBlock(t, "PGP PRIVATE KEY BLOCK", []byte("not a real private key"))

	for name, content := range map[string][]byte{
		"after the certificate":  append(append([]byte(nil), committed...), private...),
		"before the certificate": append(append([]byte(nil), private...), committed...),
		"alone":                  private,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "with-private.asc")
			if err := os.WriteFile(src, content, 0o644); err != nil {
				t.Fatal(err)
			}

			err := writeDearmored(src, filepath.Join(dir, "out.gpg"))
			if err == nil {
				t.Fatal("writeDearmored accepted a file carrying a private key block")
			}
			if !strings.Contains(err.Error(), "PGP PRIVATE KEY BLOCK") {
				t.Errorf("error does not name the offending block type: %v", err)
			}
		})
	}
}
