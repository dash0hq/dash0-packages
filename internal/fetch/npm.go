// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
)

// RegistryNPM is the public npm registry.
const RegistryNPM = "https://registry.npmjs.org"

// NPMOptions configures an npm package acquisition.
type NPMOptions struct {
	// Package is the npm package name, for example "@dash0/opentelemetry".
	Package string
	// Version is the exact version to install. Ranges are not accepted: a
	// package build must be reproducible for a given pin.
	Version string
	// DestDir receives the node_modules tree. It is created if missing.
	DestDir string
	// Client and Registry default to DefaultClient() and RegistryNPM.
	Client   *http.Client
	Registry string
}

// NPM installs an exact npm package version into DestDir, verifying the
// tarball against the registry's published dist.integrity before unpacking it.
//
// It shells out to npm rather than reimplementing tarball and dependency
// resolution. Scripts are disabled: a package build must not execute arbitrary
// install hooks from the dependency tree.
func NPM(ctx context.Context, opts NPMOptions) error {
	if opts.Package == "" || opts.Version == "" {
		return fmt.Errorf("npm: Package and Version are required")
	}
	client := opts.Client
	if client == nil {
		client = DefaultClient()
	}
	registry := opts.Registry
	if registry == "" {
		registry = RegistryNPM
	}

	if err := os.MkdirAll(opts.DestDir, 0o755); err != nil {
		return err
	}

	env := append(os.Environ(), "NPM_CONFIG_UPDATE_NOTIFIER=false")
	spec := opts.Package + "@" + opts.Version

	pack := exec.CommandContext(ctx, "npm", "--loglevel=warn", "pack", spec)
	pack.Dir = opts.DestDir
	pack.Env = env
	if out, err := pack.CombinedOutput(); err != nil {
		return fmt.Errorf("npm pack %s: %s: %w", spec, out, err)
	}

	tarballs, err := filepath.Glob(filepath.Join(opts.DestDir, "*.tgz"))
	if err != nil {
		return err
	}
	if len(tarballs) != 1 {
		return fmt.Errorf("npm pack %s produced %d tarballs in %s, want exactly 1",
			spec, len(tarballs), opts.DestDir)
	}
	tarball := tarballs[0]

	// Verify before install: npm would otherwise unpack unverified content.
	integrity, err := npmIntegrity(ctx, client, registry, opts.Package, opts.Version)
	if err != nil {
		return err
	}
	if err := VerifySRI(tarball, integrity); err != nil {
		return err
	}

	install := exec.CommandContext(ctx, "npm", "--loglevel=warn", "--no-fund",
		"install", "--ignore-scripts", "--global=false", filepath.Base(tarball))
	install.Dir = opts.DestDir
	install.Env = env
	if out, err := install.CombinedOutput(); err != nil {
		return fmt.Errorf("npm install %s: %s: %w", filepath.Base(tarball), out, err)
	}

	return os.Remove(tarball)
}

// npmIntegrity returns the registry's published SRI digest for one version.
func npmIntegrity(ctx context.Context, client *http.Client, registry, name, version string) (string, error) {
	url := fmt.Sprintf("%s/%s/%s", registry, name, version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching npm metadata for %s@%s: %w", name, version, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching npm metadata for %s@%s: HTTP %d", name, version, resp.StatusCode)
	}

	var meta struct {
		Version string `json:"version"`
		Dist    struct {
			Integrity string `json:"integrity"`
		} `json:"dist"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", fmt.Errorf("decoding npm metadata for %s@%s: %w", name, version, err)
	}

	// Guard against verifying a tarball against a different version's digest.
	if meta.Version != version {
		return "", fmt.Errorf("npm metadata for %s@%s reports version %q", name, version, meta.Version)
	}
	if meta.Dist.Integrity == "" {
		return "", fmt.Errorf("npm metadata for %s@%s has no dist.integrity", name, version)
	}
	return meta.Dist.Integrity, nil
}
