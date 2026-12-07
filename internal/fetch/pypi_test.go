// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseWheelFilename(t *testing.T) {
	cases := []struct {
		filename string
		name     string
		version  string
		wantErr  bool
	}{
		{filename: "wrapt-1.17.3-py3-none-any.whl", name: "wrapt", version: "1.17.3"},
		{
			filename: "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl",
			name:     "psutil", version: "7.2.2",
		},
		// A build tag sits between version and python tag, and must not be
		// mistaken for either.
		{
			filename: "psutil-7.2.2-1-cp36-abi3-manylinux_2_28_x86_64.whl",
			name:     "psutil", version: "7.2.2",
		},
		{
			filename: "dash0_opentelemetry-0.3.1-py3-none-any.whl",
			name:     "dash0_opentelemetry", version: "0.3.1",
		},
		// Resolution runs with --only-binary=:all:, so anything that is not a
		// wheel is a resolution verification cannot vouch for.
		{filename: "dash0-opentelemetry-0.3.1.tar.gz", wantErr: true},
		{filename: "not-a-wheel.whl", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.filename, func(t *testing.T) {
			name, version, err := parseWheelFilename(tc.filename)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %s %s", name, version)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if name != tc.name || version != tc.version {
				t.Errorf("got %s %s, want %s %s", name, version, tc.name, tc.version)
			}
		})
	}
}

func TestManylinuxPlatformsPerArch(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		got, err := manylinuxPlatforms(arch)
		if err != nil {
			t.Fatal(err)
		}
		machine := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[arch]
		for _, p := range got {
			if !strings.HasSuffix(p, machine) {
				t.Errorf("%s: platform %q does not target %s", arch, p, machine)
			}
		}
	}

	// An unknown architecture must fail rather than silently resolve wheels
	// for the wrong machine.
	if _, err := manylinuxPlatforms("riscv64"); err == nil {
		t.Error("want error for an unsupported architecture, got nil")
	}
}

// pypiFixture serves one release's file list.
func pypiFixture(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/pypi/psutil/7.2.2/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

const twoWheels = `{"urls": [
  {"filename": "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl", "digests": {"sha256": "aaaa"}},
  {"filename": "psutil-7.2.2-cp36-abi3-macosx_11_0_arm64.whl",     "digests": {"sha256": "bbbb"}}
]}`

// TestPyPIDigestMatchesTheExactFile is the guard that matters: one release
// publishes many wheels, and verifying a file against another file's digest
// would accept a download nobody checked.
func TestPyPIDigestMatchesTheExactFile(t *testing.T) {
	srv := pypiFixture(t, twoWheels)

	got, err := pypiDigest(context.Background(), srv.Client(), srv.URL,
		"psutil", "7.2.2", "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl")
	if err != nil {
		t.Fatal(err)
	}
	if got != "aaaa" {
		t.Errorf("got %q, want the manylinux wheel's digest %q", got, "aaaa")
	}
}

func TestPyPIDigestRejectsUnpublishedFiles(t *testing.T) {
	srv := pypiFixture(t, twoWheels)

	_, err := pypiDigest(context.Background(), srv.Client(), srv.URL,
		"psutil", "7.2.2", "psutil-7.2.2-cp36-abi3-manylinux_2_28_s390x.whl")
	if err == nil {
		t.Fatal("want error for a file the index does not publish, got nil")
	}
}

func TestPyPIDigestRejectsMissingDigest(t *testing.T) {
	srv := pypiFixture(t, `{"urls": [
	  {"filename": "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl", "digests": {}}
	]}`)

	_, err := pypiDigest(context.Background(), srv.Client(), srv.URL,
		"psutil", "7.2.2", "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl")
	if err == nil {
		t.Fatal("want error when the index publishes no sha256, got nil")
	}
}

func TestPyPIDigestReportsIndexFailures(t *testing.T) {
	srv := pypiFixture(t, twoWheels)

	// A 404 must be an actionable error, not an empty digest that a later
	// comparison then treats as "nothing to check".
	_, err := pypiDigest(context.Background(), srv.Client(), srv.URL, "psutil", "9.9.9", "x.whl")
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("want an error naming the status, got %v", err)
	}
}

func TestVerifyPyPIDownloadsRejectsAnEmptyCache(t *testing.T) {
	// pip resolving to nothing must not read as "everything verified".
	err := verifyPyPIDownloads(context.Background(), http.DefaultClient, "https://example.invalid", t.TempDir())
	if err == nil {
		t.Fatal("want error for an empty download directory, got nil")
	}
}

// TestVerifyNoBuildHostPaths covers the leak that pip's console scripts
// produce: an absolute interpreter path that exists only on the build host.
func TestVerifyNoBuildHostPaths(t *testing.T) {
	prefix, err := pythonPrefix()
	if err != nil {
		t.Fatal(err)
	}
	if prefix == "" {
		t.Skip("no python3 on this host")
	}

	dir := t.TempDir()
	clean := filepath.Join(dir, "sitecustomize.py")
	if err := os.WriteFile(clean, []byte("import os\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyNoBuildHostPaths(dir); err != nil {
		t.Fatalf("clean tree rejected: %v", err)
	}

	script := filepath.Join(dir, "bin", "opentelemetry-instrument")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!"+prefix+"/python3\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	err = verifyNoBuildHostPaths(dir)
	if err == nil {
		t.Fatal("want error for a shebang naming the build host, got nil")
	}
	if !strings.Contains(err.Error(), "opentelemetry-instrument") {
		t.Errorf("error should name the offending file, got %v", err)
	}
}

func TestPyPIRequiresRequirements(t *testing.T) {
	if err := PyPI(context.Background(), PyPIOptions{Arch: "amd64", DestDir: t.TempDir()}); err == nil {
		t.Fatal("want error without requirements, got nil")
	}
}

// pipInvocation is what PyPI asked pip to do on its first call, captured
// while PyPI is still running because the constraints file is removed when it
// returns.
type pipInvocation struct {
	args            []string
	constraintPath  string
	constraintBody  string
	downloadDestDir string
}

// pypiWithFakePip runs PyPI far enough to record its first pip invocation,
// then fails it. Resolution is the only part these tests are about.
func pypiWithFakePip(t *testing.T, opts PyPIOptions) pipInvocation {
	t.Helper()

	var got pipInvocation
	original := pip
	t.Cleanup(func() { pip = original })
	pip = func(ctx context.Context, args []string) error {
		if got.args == nil {
			got.args = append([]string(nil), args...)
			for i, arg := range args {
				if i+1 >= len(args) {
					break
				}
				switch arg {
				case "--constraint":
					got.constraintPath = args[i+1]
					body, err := os.ReadFile(args[i+1])
					if err != nil {
						t.Error(err)
					}
					got.constraintBody = strings.TrimSpace(string(body))
				case "--dest":
					got.downloadDestDir = args[i+1]
				}
			}
		}
		return errors.New("stop after resolution")
	}

	opts.Arch = "amd64"
	opts.DestDir = t.TempDir()
	if err := PyPI(context.Background(), opts); err == nil {
		t.Fatal("want the faked pip failure to surface, got nil")
	}
	if got.args == nil {
		t.Fatal("PyPI never called pip")
	}
	return got
}

func TestPyPIPassesNoConstraintFileWhenThereAreNoConstraints(t *testing.T) {
	got := pypiWithFakePip(t, PyPIOptions{Requirements: []string{"dash0-opentelemetry==0.3.2"}})

	if got.constraintPath != "" {
		t.Errorf("pip was given --constraint %s with no constraints set", got.constraintPath)
	}
}

func TestPyPIWritesConstraintsToAFilePipIsGiven(t *testing.T) {
	got := pypiWithFakePip(t, PyPIOptions{
		Requirements: []string{"dash0-opentelemetry==0.3.2"},
		Constraints:  []string{"pyyaml==6.0.3"},
	})

	if got.constraintPath == "" {
		t.Fatalf("pip was not given --constraint <file>: %v", got.args)
	}
	if got.constraintBody != "pyyaml==6.0.3" {
		t.Errorf("constraints file holds %q, want %q", got.constraintBody, "pyyaml==6.0.3")
	}
	if filepath.Dir(got.constraintPath) == got.downloadDestDir {
		t.Error("the constraints file must not land in the download directory, which is walked expecting wheels")
	}
	for _, arg := range got.args {
		if arg == "pyyaml==6.0.3" {
			t.Error("a constraint must not be passed as a requirement, or it would install pyyaml on its own")
		}
	}
}

func TestWheelABITag(t *testing.T) {
	cases := []struct {
		filename string
		abi      string
		wantErr  bool
	}{
		{filename: "wrapt-1.17.3-py3-none-any.whl", abi: "none"},
		{
			filename: "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl",
			abi:      "abi3",
		},
		{
			filename: "pyyaml-6.0.3-cp310-cp310-manylinux_2_17_x86_64.whl",
			abi:      "cp310",
		},
		{
			filename: "psutil-7.2.2-1-cp36-abi3-manylinux_2_28_x86_64.whl",
			abi:      "abi3",
		},
		{filename: "dash0-opentelemetry-0.3.1.tar.gz", wantErr: true},
		{filename: "not-a-wheel.whl", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.filename, func(t *testing.T) {
			abi, err := wheelABITag(tc.filename)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %s", abi)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if abi != tc.abi {
				t.Errorf("got %s, want %s", abi, tc.abi)
			}
		})
	}
}

func TestTargetABITagFollowsTargetPythonVersion(t *testing.T) {
	want := "cp" + strings.ReplaceAll(TargetPythonVersion, ".", "")
	if got := targetABITag(); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestVerifyWheelABIs(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		wantErr  bool
	}{
		{name: "portable none", filename: "wrapt-1.17.3-py3-none-any.whl"},
		{
			name:     "portable abi3",
			filename: "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl",
		},
		{
			name:     "excepted distribution",
			filename: "pyyaml-6.0.3-cp310-cp310-manylinux_2_17_x86_64.whl",
		},
		{
			name:     "excepted distribution spelled differently",
			filename: "PyYAML-6.0.3-cp310-cp310-manylinux_2_17_x86_64.whl",
		},
		{
			name:     "version specific ABI without an exception",
			filename: "wrapt-1.17.3-cp310-cp310-manylinux1_x86_64.whl",
			wantErr:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.filename)
			if err := os.WriteFile(path, []byte("wheel"), 0o644); err != nil {
				t.Fatal(err)
			}

			err := verifyWheelABIs(dir)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("wheel rejected: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("want error, got nil")
			}
			if !strings.Contains(err.Error(), tc.filename) {
				t.Errorf("error should name the offending wheel, got %v", err)
			}
		})
	}
}

func TestVerifyWheelABIsAcceptsAnEmptyCache(t *testing.T) {
	if err := verifyWheelABIs(t.TempDir()); err != nil {
		t.Fatalf("empty directory rejected: %v", err)
	}
}

// TestReplaceNonPortableWheels fakes pip, because the pass it covers is the
// one the build cannot reach today: release.txt pins dash0-opentelemetry
// 0.3.1, whose only non-portable wheel is wrapt, so neither the excepted nor
// the no-portable-wheel branch runs anywhere in CI.
func TestReplaceNonPortableWheels(t *testing.T) {
	cases := []struct {
		name                string
		downloaded          string
		portableReplacement string
		wantCalls           int
		wantCache           []string
		wantErr             bool
	}{
		{
			name:                "a wheel with no exception is put back on its portable wheel",
			downloaded:          "wrapt-1.17.3-cp310-cp310-manylinux1_x86_64.whl",
			portableReplacement: "wrapt-1.17.3-py3-none-any.whl",
			wantCalls:           1,
			wantCache:           []string{"wrapt-1.17.3-py3-none-any.whl"},
		},
		{
			name:       "an excepted distribution is left alone",
			downloaded: "pyyaml-6.0.3-cp310-cp310-manylinux_2_17_x86_64.whl",
			wantCalls:  0,
			wantCache:  []string{"pyyaml-6.0.3-cp310-cp310-manylinux_2_17_x86_64.whl"},
		},
		{
			name:       "an excepted distribution under its other spelling is left alone",
			downloaded: "PyYAML-6.0.2-cp310-cp310-manylinux_2_17_x86_64.whl",
			wantCalls:  0,
			wantCache:  []string{"PyYAML-6.0.2-cp310-cp310-manylinux_2_17_x86_64.whl"},
		},
		{
			name:       "a portable wheel is not re-downloaded",
			downloaded: "psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl",
			wantCalls:  0,
			wantCache:  []string{"psutil-7.2.2-cp36-abi3-manylinux_2_28_x86_64.whl"},
		},
		{
			name:       "a distribution with no portable wheel fails the build",
			downloaded: "wrapt-1.17.3-cp310-cp310-manylinux1_x86_64.whl",
			wantCalls:  1,
			wantErr:    true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.downloaded), []byte("wheel"), 0o644); err != nil {
				t.Fatal(err)
			}

			calls := 0
			var requested []string
			original := pip
			t.Cleanup(func() { pip = original })
			pip = func(ctx context.Context, args []string) error {
				calls++
				requested = args
				if tc.portableReplacement == "" {
					return errors.New("no matching distribution found")
				}
				return os.WriteFile(filepath.Join(dir, tc.portableReplacement), []byte("wheel"), 0o644)
			}

			err := replaceNonPortableWheels(context.Background(), dir, []string{"--only-binary=:all:"})

			if calls != tc.wantCalls {
				t.Errorf("pip called %d times, want %d", calls, tc.wantCalls)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatal("want error, got nil")
				}
				if !strings.Contains(err.Error(), "wrapt 1.17.3") {
					t.Errorf("error should name the distribution and version, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var cache []string
			for _, e := range entries {
				cache = append(cache, e.Name())
			}
			if strings.Join(cache, ",") != strings.Join(tc.wantCache, ",") {
				t.Errorf("cache holds %v, want %v", cache, tc.wantCache)
			}

			if tc.wantCalls > 0 {
				joined := strings.Join(requested, " ")
				if !strings.Contains(joined, "--no-deps") {
					t.Errorf("re-download must not pull dependencies, got %q", joined)
				}
				if !strings.Contains(joined, "--only-binary=:all:") {
					t.Errorf("re-download must carry the portable flags, got %q", joined)
				}
			}
		})
	}
}
