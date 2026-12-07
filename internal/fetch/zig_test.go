// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// indexServer serves one fixed Zig download index.
func indexServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The real index mixes scalar members such as "date" in with the per-host
// objects, which is the shape the decoder has to tolerate.
const zigIndex = `{
  "0.16.0": {
    "date": "2026-04-13",
    "docs": "https://ziglang.org/documentation/0.16.0/",
    "aarch64-macos": {"tarball": "https://example.invalid/zig.tar.xz", "shasum": "abc123", "size": 1},
    "x86_64-linux": {"tarball": "https://example.invalid/zig-linux.tar.xz", "shasum": "def456", "size": 2},
    "riscv64-plan9": {"size": 3}
  }
}`

func TestZigTarball(t *testing.T) {
	srv := indexServer(t, http.StatusOK, zigIndex)

	t.Run("returns tarball and published digest", func(t *testing.T) {
		url, digest, err := zigTarball(t.Context(), srv.Client(), srv.URL, "0.16.0", "aarch64-macos")
		if err != nil {
			t.Fatal(err)
		}
		if url != "https://example.invalid/zig.tar.xz" || digest != "abc123" {
			t.Fatalf("got %q %q", url, digest)
		}
	})

	t.Run("unknown version rejected", func(t *testing.T) {
		if _, _, err := zigTarball(t.Context(), srv.Client(), srv.URL, "0.99.0", "aarch64-macos"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("host not published rejected", func(t *testing.T) {
		_, _, err := zigTarball(t.Context(), srv.Client(), srv.URL, "0.16.0", "sparc-haiku")
		if err == nil {
			t.Fatal("want reject, got accept")
		}
		if !strings.Contains(err.Error(), "sparc-haiku") {
			t.Errorf("error should name the host, got %v", err)
		}
	})

	t.Run("entry without a digest rejected", func(t *testing.T) {
		// A missing shasum must fail rather than skip verification.
		if _, _, err := zigTarball(t.Context(), srv.Client(), srv.URL, "0.16.0", "riscv64-plan9"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("scalar member is not mistaken for a host", func(t *testing.T) {
		if _, _, err := zigTarball(t.Context(), srv.Client(), srv.URL, "0.16.0", "date"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("http error surfaces", func(t *testing.T) {
		bad := indexServer(t, http.StatusInternalServerError, "")
		if _, _, err := zigTarball(t.Context(), bad.Client(), bad.URL, "0.16.0", "aarch64-macos"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("malformed json rejected", func(t *testing.T) {
		bad := indexServer(t, http.StatusOK, `{"0.16.0":`)
		if _, _, err := zigTarball(t.Context(), bad.Client(), bad.URL, "0.16.0", "aarch64-macos"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})
}

func TestZigRequiresVersion(t *testing.T) {
	if _, err := Zig(t.Context(), ZigOptions{CacheDir: t.TempDir()}); err == nil {
		t.Fatal("want reject, got accept")
	}
}

func TestZigUsesTheCachedToolchain(t *testing.T) {
	// A cached toolchain must be returned without any network call, which the
	// unreachable index URL proves.
	cache := t.TempDir()
	root := filepath.Join(cache, "zig-"+zigHost()+"-0.16.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "zig")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := Zig(t.Context(), ZigOptions{
		Version:  "0.16.0",
		CacheDir: cache,
		IndexURL: "http://127.0.0.1:1/unreachable",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != exe {
		t.Fatalf("got %q, want %q", got, exe)
	}
}

func TestZigHostMapsGoNames(t *testing.T) {
	// The index uses gnu triple spellings, not Go's.
	host := zigHost()
	for _, bad := range []string{"amd64", "arm64", "darwin"} {
		if strings.Contains(host, bad) {
			t.Errorf("host %q still carries the Go name %q", host, bad)
		}
	}
}

func TestSingleDir(t *testing.T) {
	t.Run("one directory", func(t *testing.T) {
		root := t.TempDir()
		inner := filepath.Join(root, "zig-0.16.0")
		if err := os.Mkdir(inner, 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := singleDir(root)
		if err != nil || got != inner {
			t.Fatalf("got %q, %v", got, err)
		}
	})

	t.Run("anything else is rejected", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "loose-file"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := singleDir(root); err == nil {
			t.Fatal("want reject for a loose file, got accept")
		}
	})
}

func TestArchiveExt(t *testing.T) {
	// tar detects compression from the extension, so .tar.xz must survive whole.
	if got := archiveExt("https://example.invalid/zig-0.16.0.tar.xz"); got != ".tar.xz" {
		t.Errorf("got %q, want .tar.xz", got)
	}
	if got := archiveExt("https://example.invalid/zig-0.16.0.zip"); got != ".zip" {
		t.Errorf("got %q, want .zip", got)
	}
}
