// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package fetch acquires upstream artifacts and verifies them against digests.
//
// From a package registry the expected digest is fetched fresh for the
// resolved version rather than stored in this repository, following
// open-telemetry/opentelemetry-packaging. npm, PyPI and RubyGems refuse to
// replace a published version, so the registry's digest for it does not
// change after the fact.
//
// A GitHub release asset can be deleted and uploaded again under the same
// name, and a tag can be moved, so its digest is committed next to the tag in
// release.txt. The digest GitHub reports then only confirms the pin; it never
// replaces it.
//
// Everything takes a context.Context and an explicit *http.Client, so callers
// control timeouts and transport. That is the shape worth upstreaming as a
// packaging/fetch package; the equivalents in packaging/builder/download.go are
// unexported and use a package-level client with a fixed timeout.
package fetch

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// DefaultTimeout bounds a single acquisition, including any child process.
const DefaultTimeout = 10 * time.Minute

// DefaultClient is a reasonable client for callers without their own.
func DefaultClient() *http.Client {
	return &http.Client{Timeout: DefaultTimeout}
}

// ReadPinnedVersion reads a version pin, skipping blank lines and comments so
// the file can carry a Renovate annotation:
//
//	# renovate: datasource=npm depName=@dash0/opentelemetry
//	4.2.13
//
// It reads the same grammar as ReadReleasePin, but refuses a pin that carries
// asset digests: a caller that wants only the version would drop them, and a
// digest nothing checks is worse than none. A leading "v" is preserved; callers
// strip it if their registry does not use it.
func ReadPinnedVersion(path string) (string, error) {
	pin, err := ReadReleasePin(path)
	if err != nil {
		return "", err
	}
	if pin.SHA256 != nil {
		return "", fmt.Errorf("%s pins asset digests; read it with ReadReleasePin so they are checked", path)
	}
	return pin.Version, nil
}

// reallyMarker separates the version a package reports from the version whose
// content it ships, as in 4.2.14+really4.2.13.
const reallyMarker = "+really"

// ContentVersion returns the version to fetch for a pinned version. A pin of
// the form "<reported>+really<content>" ships the content of an earlier
// release under a version that sorts above <reported>, so the part after the
// last marker is fetched. Any other pin is returned unchanged.
//
// A leading "v" on the pin carries over to the content version, so a tag pin
// such as v0.2.0+really0.1.0 fetches the tag v0.1.0.
func ContentVersion(version string) (string, error) {
	i := strings.LastIndex(version, reallyMarker)
	if i < 0 {
		return version, nil
	}
	content := version[i+len(reallyMarker):]
	if content == "" || i == 0 {
		return "", fmt.Errorf("%q needs a version on both sides of %s", version, reallyMarker)
	}
	if strings.HasPrefix(version, "v") && !strings.HasPrefix(content, "v") {
		content = "v" + content
	}
	return content, nil
}

// ReleasePin is a version pin, plus the SHA-256 of each release asset for a
// component fetched from GitHub Releases.
type ReleasePin struct {
	Version string
	// SHA256 maps an asset label to the hex digest committed for it. The
	// label is a name the component chooses that stays the same across
	// releases, so a version bump never has to rewrite it.
	SHA256 map[string]string
}

// AssetSHA256 returns the digest pinned for the asset with the given label.
func (p ReleasePin) AssetSHA256(label string) (string, error) {
	digest, ok := p.SHA256[label]
	if !ok {
		return "", fmt.Errorf("no SHA-256 pinned for asset %q of %s", label, p.Version)
	}
	return digest, nil
}

// sha256Hex matches a lowercase hex SHA-256 digest.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ReadReleasePin reads a pin file. Every line that is not blank or a comment is
// either a bare version or "<version> <sha256> <label>", one line per release
// asset:
//
//	# renovate: datasource=github-release-attachments depName=dash0hq/opentelemetry-java-distribution
//	v0.2.0 70c56ba0b33547601775c8ee51f8621f89fc930b7bc91e987c6eb85b651ce2c1 javaagent
//
// Each asset line repeats the version, because Renovate updates a version and a
// digest together only when they sit in the same match. All lines must agree on
// the version, and the two forms cannot be mixed.
func ReadReleasePin(path string) (ReleasePin, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ReleasePin{}, fmt.Errorf("reading version pin: %w", err)
	}

	var pin ReleasePin
	bare := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		switch len(fields) {
		case 1:
			bare++
		case 3:
			digest, label := fields[1], fields[2]
			if !sha256Hex.MatchString(digest) {
				return ReleasePin{}, fmt.Errorf("%s: %q is not a lowercase hex SHA-256", path, digest)
			}
			if pin.SHA256 == nil {
				pin.SHA256 = map[string]string{}
			}
			if _, dup := pin.SHA256[label]; dup {
				return ReleasePin{}, fmt.Errorf("%s: asset %q is pinned twice", path, label)
			}
			pin.SHA256[label] = digest
		default:
			return ReleasePin{}, fmt.Errorf("%s: %q is neither a version nor \"<version> <sha256> <label>\"", path, line)
		}
		if pin.Version != "" && pin.Version != fields[0] {
			return ReleasePin{}, fmt.Errorf("%s pins both %s and %s", path, pin.Version, fields[0])
		}
		pin.Version = fields[0]
	}
	if pin.Version == "" {
		return ReleasePin{}, fmt.Errorf("no version found in %s", path)
	}
	if bare > 0 && pin.SHA256 != nil {
		return ReleasePin{}, fmt.Errorf("%s mixes a bare version with asset digests", path)
	}
	return pin, nil
}
