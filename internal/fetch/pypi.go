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
	"strings"
)

// RegistryPyPI is the public Python package index.
const RegistryPyPI = "https://pypi.org"

// TargetPythonVersion is the interpreter version pip resolves wheels for.
//
// It is the lowest version the distribution supports, not the newest: a wheel
// selected for 3.10 also imports on 3.13, while one selected for 3.13 may not
// import on 3.10. Resolving at the floor is what makes a single package work
// across every interpreter in the supported range.
const TargetPythonVersion = "3.10"

// portableABIs are the ABI tags of a wheel that loads on every interpreter in
// the supported range. A wheel tagged none carries no compiled code at all,
// and one tagged abi3 carries code written against the stable CPython C API.
var portableABIs = map[string]struct{}{"abi3": {}, "none": {}}

// abiExceptions names the distributions allowed to ship a wheel built for a
// single interpreter version, keyed by normalized name.
//
// A distribution belongs here only when its compiled extension is optional and
// it falls back to a complete pure-Python implementation if that extension
// fails to load, so the wheel still works on an interpreter its ABI tag
// excludes. PyYAML qualifies: it imports its accelerator inside a try block and
// sets __with_libyaml__ to False when the import raises. PyYAML has never
// published a wheel with a portable ABI, and dash0-opentelemetry has required
// it since 0.3.2, so without this exception the python component cannot be
// built at all.
//
// A distribution with no such fallback does not qualify, whatever its size,
// because its wheel fails to import on every interpreter but one.
var abiExceptions = map[string]struct{}{"pyyaml": {}}

// PyPIOptions configures a Python package acquisition.
type PyPIOptions struct {
	// Requirements are exact pins, for example "dash0-opentelemetry==0.3.1".
	// Ranges are not accepted: a package build must be reproducible.
	Requirements []string
	// Constraints bound a transitive dependency without requiring it, for
	// example "pyyaml==6.0.3". A requirement decides what is installed; a
	// constraint decides which version, and only if something else pulls it
	// in. It is what pins a dependency the distribution deliberately leaves
	// unbounded, without changing what the distribution declares.
	Constraints []string
	// Arch is the target architecture, "amd64" or "arm64".
	Arch string
	// DestDir receives the installed tree. It is created if missing.
	DestDir string
	// Client and Index default to DefaultClient() and RegistryPyPI.
	Client *http.Client
	Index  string
}

// PyPI installs a pinned Python dependency closure into DestDir for a target
// architecture, independent of the interpreter running the build.
//
// Acquisition is split in two so that nothing unverified is ever unpacked:
// pip first downloads the resolved closure into a scratch directory, every
// file in it is checked against the digest the index publishes for that exact
// file, and only then does pip install from that local directory with
// --no-index, so it cannot reach back out for a file that was never checked.
func PyPI(ctx context.Context, opts PyPIOptions) error {
	if len(opts.Requirements) == 0 {
		return fmt.Errorf("pypi: Requirements are required")
	}
	client := opts.Client
	if client == nil {
		client = DefaultClient()
	}
	index := opts.Index
	if index == "" {
		index = RegistryPyPI
	}

	platforms, err := manylinuxPlatforms(opts.Arch)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(opts.DestDir, 0o755); err != nil {
		return err
	}

	cache, err := os.MkdirTemp("", "dash0-pypi-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(cache)

	// Resolving for an explicit platform and ABI rather than the build host's
	// keeps the package identical whichever machine builds it. Only a portable
	// ABI reaches the installed tree: resolution permits the target
	// interpreter's ABI so that a distribution in abiExceptions can be found at
	// all, and replaceNonPortableWheels puts every other distribution back on
	// its portable wheel before anything is installed.
	portableResolution := []string{
		"--only-binary=:all:",
		"--python-version", TargetPythonVersion,
		"--implementation", "cp",
		"--abi", "abi3",
		"--abi", "none",
	}
	for _, p := range platforms {
		portableResolution = append(portableResolution, "--platform", p)
	}

	resolution := append(append([]string{}, portableResolution...), "--abi", targetABITag())

	var constraintFlags []string
	if len(opts.Constraints) > 0 {
		file, err := os.CreateTemp("", "dash0-pypi-constraints-*.txt")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		_, writeErr := file.WriteString(strings.Join(opts.Constraints, "\n") + "\n")
		if closeErr := file.Close(); writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			return writeErr
		}
		constraintFlags = []string{"--constraint", file.Name()}
	}

	download := append([]string{"-m", "pip", "download", "--dest", cache, "--quiet"}, resolution...)
	download = append(download, constraintFlags...)
	if err := pip(ctx, append(download, opts.Requirements...)); err != nil {
		return err
	}

	if err := replaceNonPortableWheels(ctx, cache, portableResolution); err != nil {
		return err
	}

	if err := verifyWheelABIs(cache); err != nil {
		return err
	}

	if err := verifyPyPIDownloads(ctx, client, index, cache); err != nil {
		return fmt.Errorf("verifying downloaded Python packages: %w", err)
	}

	install := append([]string{
		"-m", "pip", "install",
		"--target", opts.DestDir,
		"--no-compile", "--quiet",
		"--no-index", "--find-links", cache,
	}, resolution...)
	install = append(install, constraintFlags...)
	if err := pip(ctx, append(install, opts.Requirements...)); err != nil {
		return err
	}

	// pip generates console scripts under bin/ with a shebang naming the
	// interpreter that ran the install — an absolute path on the build host,
	// which does not exist on the target. An injected tree is imported, never
	// executed, so nothing needs them and shipping dead scripts that also vary
	// by build host is strictly worse than not shipping them.
	if err := os.RemoveAll(filepath.Join(opts.DestDir, "bin")); err != nil {
		return err
	}

	return verifyNoBuildHostPaths(opts.DestDir)
}

// verifyNoBuildHostPaths fails the build if anything in the installed tree
// still refers to the build host's interpreter. Removing bin/ covers the way
// pip leaks it today; this catches the next way, rather than letting a package
// ship a path that resolves only on the machine that built it.
func verifyNoBuildHostPaths(dir string) error {
	prefix, err := pythonPrefix()
	if err != nil || prefix == "" || prefix == "/" {
		return err
	}

	return filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		// Only text-sized files can plausibly carry a shebang or a recorded
		// path; skipping large ones keeps this from reading whole wheels.
		if info.Size() > 1<<20 {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), prefix) {
			rel, _ := filepath.Rel(dir, path)
			return fmt.Errorf("%s refers to the build host's interpreter at %s", rel, prefix)
		}
		return nil
	})
}

// pythonPrefix is the directory holding the build host's interpreter.
func pythonPrefix() (string, error) {
	path, err := exec.LookPath("python3")
	if err != nil {
		return "", nil
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Dir(resolved), nil
}

// manylinuxPlatforms returns the platform tags pip may resolve wheels for.
// These match upstream's list, because the packages target the same distros.
func manylinuxPlatforms(arch string) ([]string, error) {
	var machine string
	switch arch {
	case "amd64":
		machine = "x86_64"
	case "arm64":
		machine = "aarch64"
	default:
		return nil, fmt.Errorf("unsupported architecture for Python: %q", arch)
	}
	return []string{
		"manylinux2014_" + machine,
		"manylinux_2_17_" + machine,
		"manylinux_2_28_" + machine,
		"manylinux1_" + machine,
	}, nil
}

// verifyPyPIDownloads checks every downloaded file against the digest the
// index publishes for it. The expected digest is fetched fresh for the
// resolved version rather than stored in this repository, so a tampered or
// corrupted download is caught without a local hash list to keep current.
func verifyPyPIDownloads(ctx context.Context, client *http.Client, index, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	checked := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name, version, err := parseWheelFilename(e.Name())
		if err != nil {
			return err
		}
		want, err := pypiDigest(ctx, client, index, name, version, e.Name())
		if err != nil {
			return err
		}
		if err := VerifySHA256(filepath.Join(dir, e.Name()), want); err != nil {
			return err
		}
		checked++
	}

	if checked == 0 {
		return fmt.Errorf("no files were downloaded to %s", dir)
	}
	return nil
}

// parseWheelFilename splits a wheel name into its distribution and version.
// Only wheels are expected, because resolution runs with --only-binary=:all:;
// anything else is a resolution the verification step cannot vouch for.
func parseWheelFilename(filename string) (name, version string, err error) {
	if !strings.HasSuffix(filename, ".whl") {
		return "", "", fmt.Errorf("not a wheel: %s", filename)
	}
	// {distribution}-{version}(-{build})?-{python}-{abi}-{platform}.whl
	parts := strings.Split(strings.TrimSuffix(filename, ".whl"), "-")
	if len(parts) < 5 {
		return "", "", fmt.Errorf("cannot parse wheel filename: %s", filename)
	}
	return parts[0], parts[1], nil
}

// wheelABITag returns the ABI field of a wheel filename, which is the
// second-to-last of the dash-separated fields.
func wheelABITag(filename string) (string, error) {
	if !strings.HasSuffix(filename, ".whl") {
		return "", fmt.Errorf("not a wheel: %s", filename)
	}
	parts := strings.Split(strings.TrimSuffix(filename, ".whl"), "-")
	if len(parts) < 5 {
		return "", fmt.Errorf("cannot parse wheel filename: %s", filename)
	}
	return parts[len(parts)-2], nil
}

// targetABITag is the ABI tag of a wheel built for TargetPythonVersion, so
// that the two cannot drift apart.
func targetABITag() string {
	return "cp" + strings.ReplaceAll(TargetPythonVersion, ".", "")
}

// normalizeDistributionName applies the PEP 503 normalization that makes two
// spellings of one distribution compare equal.
func normalizeDistributionName(name string) string {
	return strings.ToLower(strings.NewReplacer("_", "-", ".", "-").Replace(name))
}

// wheelIsAllowedABI says whether a wheel may be installed under the ABI
// policy: either its ABI is portable, or its distribution is an exception.
func wheelIsAllowedABI(filename string) (bool, error) {
	abi, err := wheelABITag(filename)
	if err != nil {
		return false, err
	}
	if _, ok := portableABIs[abi]; ok {
		return true, nil
	}
	name, _, err := parseWheelFilename(filename)
	if err != nil {
		return false, err
	}
	_, ok := abiExceptions[normalizeDistributionName(name)]
	return ok, nil
}

// replaceNonPortableWheels swaps every wheel in dir that was built for a
// single interpreter version for the portable wheel of the same version,
// leaving the distributions in abiExceptions alone.
//
// Resolution has to permit a version-specific ABI, because pip applies --abi
// to the whole run rather than to one distribution, so without it a
// distribution in abiExceptions cannot be found at all. pip then ranks a
// platform-specific wheel above an any wheel, so a distribution publishing
// both would silently stop using its portable one. This pass puts it back, and
// fails the build when a distribution with no exception publishes no portable
// wheel for the version that was resolved.
func replaceNonPortableWheels(ctx context.Context, dir string, portableResolution []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		allowed, err := wheelIsAllowedABI(e.Name())
		if err != nil {
			return err
		}
		if allowed {
			continue
		}

		name, version, err := parseWheelFilename(e.Name())
		if err != nil {
			return err
		}
		download := append([]string{
			"-m", "pip", "download", "--dest", dir, "--quiet", "--no-deps",
		}, portableResolution...)
		if err := pip(ctx, append(download, name+"=="+version)); err != nil {
			return fmt.Errorf(
				"%s %s publishes no wheel with a portable ABI and is not in abiExceptions: %w",
				name, version, err)
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// verifyWheelABIs fails when the download cache holds a wheel built for a
// single interpreter version whose distribution is not in abiExceptions.
func verifyWheelABIs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		allowed, err := wheelIsAllowedABI(e.Name())
		if err != nil {
			return err
		}
		if allowed {
			continue
		}
		abi, _ := wheelABITag(e.Name())
		name, _, _ := parseWheelFilename(e.Name())
		return fmt.Errorf(
			"%s is built for a single interpreter version (ABI %s) and %s is not in abiExceptions",
			e.Name(), abi, normalizeDistributionName(name))
	}
	return nil
}

// pypiDigest returns the SHA-256 the index publishes for one file of one
// release.
func pypiDigest(ctx context.Context, client *http.Client, index, name, version, filename string) (string, error) {
	url := fmt.Sprintf("%s/pypi/%s/%s/json", index, name, version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching PyPI metadata for %s %s: %w", name, version, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching PyPI metadata for %s %s: HTTP %d", name, version, resp.StatusCode)
	}

	var meta struct {
		URLs []struct {
			Filename string `json:"filename"`
			Digests  struct {
				SHA256 string `json:"sha256"`
			} `json:"digests"`
		} `json:"urls"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", fmt.Errorf("decoding PyPI metadata for %s %s: %w", name, version, err)
	}

	// Match on the exact filename: one release publishes many wheels, and
	// verifying against the wrong one is the mistake this guards against.
	for _, u := range meta.URLs {
		if u.Filename != filename {
			continue
		}
		if u.Digests.SHA256 == "" {
			return "", fmt.Errorf("PyPI publishes no sha256 for %s", filename)
		}
		return u.Digests.SHA256, nil
	}
	return "", fmt.Errorf("PyPI metadata for %s %s lists no file named %s", name, version, filename)
}

// pip runs the build host's interpreter. Only resolution and unpacking happen
// here; nothing from the downloaded tree is executed.
var pip = func(ctx context.Context, args []string) error {
	python := "python3"
	if path, err := exec.LookPath("python3"); err == nil {
		python = path
	}

	cmd := exec.CommandContext(ctx, python, args...)
	cmd.Env = append(os.Environ(), "PIP_DISABLE_PIP_VERSION_CHECK=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pip %s: %s: %w", args[2], out, err)
	}
	return nil
}
