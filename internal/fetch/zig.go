// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// IndexZig is the Zig download index, which publishes a SHA-256 for every
// tarball it lists.
const IndexZig = "https://ziglang.org/download/index.json"

// ZigOptions configures a Zig toolchain acquisition.
type ZigOptions struct {
	// Version is the exact Zig release, for example "0.16.0".
	Version string
	// CacheDir holds unpacked toolchains, one directory per version and host.
	CacheDir string
	// Client and IndexURL default to DefaultClient() and IndexZig.
	Client   *http.Client
	IndexURL string
}

// Zig returns the path to a zig executable of the requested version,
// downloading and unpacking it into CacheDir if it is not already there.
//
// The toolchain is fetched rather than taken from PATH because the version is
// not ours to choose: the injector's build pins it, and building with a
// different Zig either fails outright or produces a binary nobody can
// reproduce. A build dependency that a machine happens to satisfy is not a
// build dependency.
func Zig(ctx context.Context, opts ZigOptions) (string, error) {
	if opts.Version == "" {
		return "", fmt.Errorf("zig: Version is required")
	}
	client := opts.Client
	if client == nil {
		client = DefaultClient()
	}
	indexURL := opts.IndexURL
	if indexURL == "" {
		indexURL = IndexZig
	}

	host := zigHost()
	root := filepath.Join(opts.CacheDir, fmt.Sprintf("zig-%s-%s", host, opts.Version))
	exe := filepath.Join(root, "zig")
	if _, err := os.Stat(exe); err == nil {
		return exe, nil
	}

	url, digest, err := zigTarball(ctx, client, indexURL, opts.Version, host)
	if err != nil {
		return "", err
	}

	// Unpack within the cache directory so the final rename is same-filesystem.
	if err := os.MkdirAll(opts.CacheDir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(opts.CacheDir, "zig-download-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)

	tarball := filepath.Join(tmp, "zig"+archiveExt(url))
	if err := download(ctx, client, url, tarball); err != nil {
		return "", err
	}
	if err := VerifySHA256(tarball, digest); err != nil {
		return "", err
	}

	// Unpack beside the final location, then rename: a half-extracted tree must
	// never be mistaken for a usable toolchain by the next build.
	unpacked := filepath.Join(tmp, "unpacked")
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		return "", err
	}
	if err := Untar(ctx, tarball, unpacked); err != nil {
		return "", err
	}

	inner, err := singleDir(unpacked)
	if err != nil {
		return "", fmt.Errorf("unpacking zig %s: %w", opts.Version, err)
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(inner, root); err != nil {
		return "", err
	}

	if _, err := os.Stat(exe); err != nil {
		return "", fmt.Errorf("zig %s unpacked without a zig executable: %w", opts.Version, err)
	}
	return exe, nil
}

// zigHost is the key the download index uses for this machine.
func zigHost() string {
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	}
	os := runtime.GOOS
	if os == "darwin" {
		os = "macos"
	}
	return arch + "-" + os
}

// zigTarball returns the download URL and published SHA-256 for one version
// and host.
func zigTarball(ctx context.Context, client *http.Client, indexURL, version, host string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("fetching zig index: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("fetching zig index: HTTP %d", resp.StatusCode)
	}

	// Every release maps host keys to objects, but also carries scalar members
	// such as "date" and "docs", so the value type has to be tolerated.
	var index map[string]map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&index); err != nil {
		return "", "", fmt.Errorf("decoding zig index: %w", err)
	}

	release, ok := index[version]
	if !ok {
		return "", "", fmt.Errorf("zig index has no release %q", version)
	}
	raw, ok := release[host]
	if !ok {
		return "", "", fmt.Errorf("zig %s is not published for %s", version, host)
	}

	var build struct {
		Tarball string `json:"tarball"`
		Shasum  string `json:"shasum"`
	}
	if err := json.Unmarshal(raw, &build); err != nil {
		return "", "", fmt.Errorf("decoding zig %s/%s entry: %w", version, host, err)
	}
	if build.Tarball == "" || build.Shasum == "" {
		return "", "", fmt.Errorf("zig %s/%s entry has no tarball or shasum", version, host)
	}
	return build.Tarball, build.Shasum, nil
}

// download writes a URL to a file, leaving nothing behind on failure.
func download(ctx context.Context, client *http.Client, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: HTTP %d", url, resp.StatusCode)
	}

	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(dest)
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	return f.Close()
}

// Untar extracts an archive into an existing directory, letting tar detect the
// compression.
//
// It shells out rather than using archive/tar: Zig ships .tar.xz, which needs
// an xz decoder Go's standard library does not have, and tar also applies the
// entry modes and symlinks that a payload tree depends on.
func Untar(ctx context.Context, archive, dest string) error {
	cmd := exec.CommandContext(ctx, "tar", "-xf", archive, "-C", dest)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("extracting %s: %s: %w", filepath.Base(archive), out, err)
	}
	return nil
}

// archiveExt keeps the archive's extension so tar can detect its compression.
func archiveExt(url string) string {
	if filepath.Ext(url) == ".xz" {
		return ".tar.xz"
	}
	return filepath.Ext(url)
}

// singleDir returns the one directory inside root, which is how these tarballs
// are laid out. Anything else means the archive is not what we expect.
func singleDir(root string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		return "", fmt.Errorf("expected exactly one directory in the archive, got %d entries", len(entries))
	}
	return filepath.Join(root, entries[0].Name()), nil
}
