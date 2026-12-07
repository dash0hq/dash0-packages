// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

const (
	keyringName        = "keyring"
	keyringPackageName = "dash0-keyring"

	keyringAptPath = "/usr/share/keyrings/dash0-archive-keyring.pgp"
	keyringRpmPath = "/etc/pki/rpm-gpg/RPM-GPG-KEY-dash0"
	keyringDocPath = "/usr/share/doc/" + keyringPackageName + "/README.md"

	keyringAptSourcesName = "dash0.sources"
	keyringAptSourcesPath = "/etc/apt/sources.list.d/" + keyringAptSourcesName
	keyringRpmRepoName    = "dash0.repo"
	keyringRpmRepoPath    = "/etc/yum.repos.d/" + keyringRpmRepoName

	keyringBlockType = "PGP PUBLIC KEY BLOCK"
)

// armourHeader and armourEnd are the markers go-crypto's armor package uses to
// find a block, repeated here because the checksum this file verifies has to be
// the one that package stopped at.
var (
	armourHeader = []byte("-----BEGIN ")
	armourEnd    = []byte("-----END ")
)

// Keyring is the dash0-keyring package: the Dash0 signing certificate, staged
// at the path each package manager reads a third-party archive key from.
//
// apt selects the encoding by file extension and rpm --import by content, and
// rpm --import takes only the armoured form, so one certificate ships in two
// encodings. The .pgp path holds the dearmored form because the Debian page on
// third-party repositories asks for binary there; the README records which
// extension apt accepts which encoding at.
//
// It also installs the repository definition each package manager reads, so
// that removing this package removes the definition that names the certificate
// it just deleted. Without that, an apt host keeps a sources entry pointing at
// a keyring file that is gone, and every apt-get update after the removal exits
// 100 with NO_PUBKEY.
//
// Noarch because the payload is a certificate. No PostInstall and no PreRemove,
// so nothing in this package runs as root at install or removal time. The
// package signing ADR also asked for no configuration; the two repository
// definitions are configuration, and they are here because the removal they
// repair cannot be repaired from the repository afterwards. They ship as plain
// files rather than as conffiles, because dpkg leaves an edited conffile on
// disk through apt-get remove, which is the state this package exists to avoid.
// No Relations because it replaces no upstream package.
var Keyring = builder.Component{
	Name:         keyringName,
	PackageName:  keyringPackageName,
	Description:  "Dash0 Package Signing Certificate",
	Noarch:       true,
	ContentsFunc: keyringContents,
}

// certificatePath is the armoured certificate committed to the repository, the
// single copy that both staged files are derived from.
func certificatePath(cfg builder.Config) string {
	return filepath.Join(filepath.Dir(cfg.PackagingDir), "repo", "keys", "dash0.asc")
}

func keyringContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-keyring-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	armoured := certificatePath(cfg)
	dearmored := filepath.Join(staging, filepath.Base(keyringAptPath))
	if err := writeDearmored(armoured, dearmored); err != nil {
		return nil, cleanup, fmt.Errorf("%s: %w", keyringName, err)
	}

	common := commonDir(cfg, keyringName)
	return files.Contents{
		builder.RegularFile(dearmored, keyringAptPath, 0o644),
		builder.RegularFile(armoured, keyringRpmPath, 0o644),
		builder.RegularFile(filepath.Join(common, keyringAptSourcesName),
			keyringAptSourcesPath, 0o644),
		builder.RegularFile(filepath.Join(common, keyringRpmRepoName),
			keyringRpmRepoPath, 0o644),
		builder.RegularFile(filepath.Join(common, "README.md"),
			keyringDocPath, 0o644),
	}, cleanup, nil
}

// writeDearmored decodes an armoured OpenPGP certificate and writes the raw
// packet stream, which is what gpg --dearmor produces from the same input.
// armourBlocks splits data at every line-start BEGIN marker and returns one
// slice per block, each bounded by the start of the next. go-crypto's
// armor.Decode reads through a buffered reader that overshoots the block it
// decodes, so a caller that hands it the whole file gets the first block and
// loses the rest.
func armourBlocks(data []byte) [][]byte {
	var starts []int
	for offset := 0; ; {
		next := bytes.Index(data[offset:], armourHeader)
		if next < 0 {
			break
		}
		at := offset + next
		if at == 0 || data[at-1] == '\n' {
			starts = append(starts, at)
		}
		offset = at + len(armourHeader)
	}

	blocks := make([][]byte, len(starts))
	for i, start := range starts {
		end := len(data)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		blocks[i] = data[start:end]
	}
	return blocks
}

func writeDearmored(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("reading the certificate: %w", err)
	}

	blocks := armourBlocks(data)
	if len(blocks) == 0 {
		return fmt.Errorf("%s carries no armoured block", src)
	}

	var packets bytes.Buffer
	for i, armoured := range blocks {
		block, err := armor.Decode(bytes.NewReader(armoured))
		if err != nil {
			return fmt.Errorf("decoding block %d of %s: %w", i, src, err)
		}
		if block.Type != keyringBlockType {
			return fmt.Errorf("block %d of %s is a %q block, want %q",
				i, src, block.Type, keyringBlockType)
		}

		decoded := packets.Len()
		if _, err := io.Copy(&packets, block.Body); err != nil {
			return fmt.Errorf("decoding block %d of %s: %w", i, src, err)
		}
		if err := verifyArmourChecksum(armoured, packets.Bytes()[decoded:]); err != nil {
			return fmt.Errorf("block %d of %s: %w", i, src, err)
		}
	}

	if packets.Len() == 0 {
		return fmt.Errorf("%s decoded to no bytes", src)
	}

	return os.WriteFile(dst, packets.Bytes(), 0o644)
}

// verifyArmourChecksum compares the CRC24 trailer of an armoured block against
// the bytes it decoded to. go-crypto does not check it, so without this a
// corrupted certificate decodes without error into a keyring gpg refuses to
// read. A block carrying no trailer is accepted, because RFC 9580 makes it
// optional.
func verifyArmourChecksum(armoured, decoded []byte) error {
	var trailer []byte
	for _, line := range bytes.Split(armoured, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if bytes.HasPrefix(line, armourEnd) {
			break
		}
		if len(line) == 5 && line[0] == '=' {
			trailer = line[1:]
			break
		}
	}
	if trailer == nil {
		return nil
	}

	sum := crc24(decoded)
	want := base64.StdEncoding.EncodeToString([]byte{byte(sum >> 16), byte(sum >> 8), byte(sum)})
	if string(trailer) != want {
		return fmt.Errorf("armour trailer is =%s but the decoded bytes check as =%s, "+
			"so the block is corrupt", trailer, want)
	}
	return nil
}

// crc24 is the checksum an OpenPGP armour trailer carries, defined in RFC 9580
// section 6.
func crc24(data []byte) uint32 {
	sum := uint32(0xb704ce)
	for _, b := range data {
		sum ^= uint32(b) << 16
		for range 8 {
			sum <<= 1
			if sum&0x1000000 != 0 {
				sum ^= 0x1864cfb
			}
		}
	}
	return sum & 0xffffff
}
