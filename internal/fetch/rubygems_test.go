// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testLockfile = `PATH
  remote: ..
  specs:
    dash0-opentelemetry (0.1.0)
      opentelemetry-sdk (~> 1.13.1)

GEM
  remote: https://rubygems.org/
  specs:
    bigdecimal (4.1.3)
    google-protobuf (4.36.2)
      bigdecimal
    google-protobuf (4.36.2-aarch64-linux-gnu)
      bigdecimal
    google-protobuf (4.36.2-x86_64-linux-gnu)
      bigdecimal
    google-protobuf (4.36.2-x86_64-linux-musl)
      bigdecimal
    opentelemetry-sdk (1.13.1)
      opentelemetry-api (~> 1.1)

PLATFORMS
  ruby
  x86_64-linux-gnu

DEPENDENCIES
  dash0-opentelemetry!

CHECKSUMS
  bigdecimal (4.1.3) sha256=aaaa
  dash0-opentelemetry (0.1.0)
  google-protobuf (4.36.2-x86_64-linux-gnu) sha256=bbbb

BUNDLED WITH
  4.0.16
`

func TestParseLockfile(t *testing.T) {
	lock, err := parseLockfile(testLockfile)
	if err != nil {
		t.Fatal(err)
	}

	// The PATH gem is the caller's to stage, and dependency lines are not gems.
	if _, ok := lock.specs["dash0-opentelemetry"]; ok {
		t.Error("PATH gem must not be listed")
	}
	if _, ok := lock.specs["opentelemetry-api"]; ok {
		t.Error("a dependency line must not be listed as a gem")
	}
	if got := len(lock.specs["google-protobuf"]); got != 4 {
		t.Errorf("google-protobuf variants: got %d, want 4", got)
	}
	if got := lock.checksums["google-protobuf-4.36.2-x86_64-linux-gnu"]; got != "bbbb" {
		t.Errorf("platform checksum: got %q", got)
	}
	if got := lock.checksums["bigdecimal-4.1.3"]; got != "aaaa" {
		t.Errorf("ruby checksum: got %q", got)
	}
}

func TestParseLockfileRejectsUnverifiableSources(t *testing.T) {
	cases := map[string]string{
		"other registry": strings.Replace(testLockfile, "https://rubygems.org/", "https://gems.example.com/", 1),
		"git source":     "GIT\n  remote: https://github.com/x/y\n  specs:\n    y (1.0)\n\n" + testLockfile,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseLockfile(data); err == nil {
				t.Fatal("want reject, got accept")
			}
		})
	}
}

func TestParseLockedGem(t *testing.T) {
	cases := []struct {
		entry   string
		want    Gem
		wantErr bool
	}{
		{entry: "rack (3.1.0)", want: Gem{"rack", "3.1.0", "ruby"}},
		{entry: "google-protobuf (4.36.2-x86_64-linux-gnu)", want: Gem{"google-protobuf", "4.36.2", "x86_64-linux-gnu"}},
		{entry: "rails (8.0.0.beta1)", want: Gem{"rails", "8.0.0.beta1", "ruby"}},
		{entry: "rack", wantErr: true},
		{entry: "rack ()", wantErr: true},
		{entry: "rack (1.0-)", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.entry, func(t *testing.T) {
			got, err := parseLockedGem(tc.entry)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSelectGems(t *testing.T) {
	lock, err := parseLockfile(testLockfile)
	if err != nil {
		t.Fatal(err)
	}

	for arch, wantProtobuf := range map[string]string{
		"amd64": "google-protobuf-4.36.2-x86_64-linux-gnu",
		"arm64": "google-protobuf-4.36.2-aarch64-linux-gnu",
	} {
		t.Run(arch, func(t *testing.T) {
			platforms, err := gnuPlatforms(arch)
			if err != nil {
				t.Fatal(err)
			}
			gems, err := selectGems(lock, platforms, []string{"bigdecimal"})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, g := range gems {
				got = append(got, g.FullName())
			}
			want := []string{wantProtobuf, "opentelemetry-sdk-1.13.1"}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}

	// Falls back to the platform-independent variant, never to another libc's.
	musl := &lockfile{specs: map[string][]Gem{"x": {{"x", "1.0", "x86_64-linux-musl"}, {"x", "1.0", "ruby"}}}}
	gems, err := selectGems(musl, []string{"x86_64-linux-gnu", "x86_64-linux"}, nil)
	if err != nil || gems[0].Platform != "ruby" {
		t.Errorf("got %+v, %v; want the ruby variant", gems, err)
	}

	onlyMusl := &lockfile{specs: map[string][]Gem{"x": {{"x", "1.0", "x86_64-linux-musl"}}}}
	if _, err := selectGems(onlyMusl, []string{"x86_64-linux-gnu"}, nil); err == nil {
		t.Error("want error when no variant runs on the target, got nil")
	}
}

func TestGnuPlatformsRejectsUnknownArch(t *testing.T) {
	if _, err := gnuPlatforms("riscv64"); err == nil {
		t.Error("want error for an unsupported architecture, got nil")
	}
}

func TestGemspecExtensions(t *testing.T) {
	cases := map[string]struct {
		yaml string
		want []string
	}{
		"none":   {yaml: "name: x\nextensions: []\nfiles:\n- lib/x.rb\n"},
		"absent": {yaml: "name: x\nfiles:\n- lib/x.rb\n"},
		"block": {
			yaml: "name: x\nextensions:\n- ext/x/extconf.rb\n- ext/y/extconf.rb\nfiles:\n- lib/x.rb\n",
			want: []string{"ext/x/extconf.rb", "ext/y/extconf.rb"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := gemspecExtensions(bytes.NewReader(gzipBytes(t, []byte(tc.yaml))))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnpackGem(t *testing.T) {
	t.Run("extracts files", func(t *testing.T) {
		gem := writeGem(t, "extensions: []\n", map[string]string{"lib/x.rb": "puts 1"})
		dest := filepath.Join(t.TempDir(), "x-1.0")
		if err := unpackGem(gem, dest, true); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dest, "lib", "x.rb"))
		if err != nil || string(got) != "puts 1" {
			t.Errorf("got %q, %v", got, err)
		}
	})

	t.Run("rejects a native extension", func(t *testing.T) {
		gem := writeGem(t, "extensions:\n- ext/x/extconf.rb\n", map[string]string{"lib/x.rb": ""})
		err := unpackGem(gem, filepath.Join(t.TempDir(), "x"), true)
		if err == nil || !strings.Contains(err.Error(), "ext/x/extconf.rb") {
			t.Fatalf("want rejection naming the extension, got %v", err)
		}
	})

	t.Run("rejects an entry outside the gem", func(t *testing.T) {
		gem := writeGem(t, "extensions: []\n", map[string]string{"../escape.rb": ""})
		if err := unpackGem(gem, filepath.Join(t.TempDir(), "x"), true); err == nil {
			t.Fatal("want reject, got accept")
		}
	})
}

func TestRubyGems(t *testing.T) {
	gem := writeGem(t, "extensions: []\n", map[string]string{"lib/opentelemetry-sdk.rb": "# sdk"})
	gemData, err := os.ReadFile(gem)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(gemData)
	digest := hex.EncodeToString(sum[:])

	lockfile := `GEM
  remote: https://rubygems.org/
  specs:
    opentelemetry-sdk (1.13.1)

CHECKSUMS
  opentelemetry-sdk (1.13.1) sha256=%s
`

	serve := func(t *testing.T, publishedSHA string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/rubygems/opentelemetry-sdk/versions/1.13.1.json":
				fmt.Fprintf(w, `{"version":"1.13.1","platform":"ruby","sha":"%s"}`, publishedSHA)
			case "/gems/opentelemetry-sdk-1.13.1.gem":
				_, _ = w.Write(gemData)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	run := func(t *testing.T, srv *httptest.Server, lockedSHA string) (string, error) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "Gemfile.lock")
		if err := os.WriteFile(lockPath, []byte(fmt.Sprintf(lockfile, lockedSHA)), 0o644); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, "tree")
		_, err := RubyGems(t.Context(), RubyGemsOptions{
			Lockfile: lockPath, Arch: "amd64", DestDir: dest, Client: srv.Client(), Registry: srv.URL,
		})
		return dest, err
	}

	t.Run("installs a verified gem", func(t *testing.T) {
		dest, err := run(t, serve(t, digest), digest)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dest, "gems", "opentelemetry-sdk-1.13.1", "lib", "opentelemetry-sdk.rb")); err != nil {
			t.Error(err)
		}
	})

	t.Run("rejects a lockfile that disagrees with the registry", func(t *testing.T) {
		if _, err := run(t, serve(t, digest), strings.Repeat("0", 64)); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("rejects a gem the lockfile has no checksum for", func(t *testing.T) {
		dir := t.TempDir()
		lockPath := filepath.Join(dir, "Gemfile.lock")
		unchecked := lockfile[:strings.Index(lockfile, "CHECKSUMS")]
		if err := os.WriteFile(lockPath, []byte(unchecked), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := RubyGems(t.Context(), RubyGemsOptions{
			Lockfile: lockPath, Arch: "amd64", DestDir: filepath.Join(dir, "tree"),
			Client: http.DefaultClient, Registry: serve(t, digest).URL,
		})
		if err == nil || !strings.Contains(err.Error(), "no CHECKSUMS entry") {
			t.Fatalf("want a missing-checksum error, got %v", err)
		}
	})

	t.Run("rejects a download that does not match the registry", func(t *testing.T) {
		other := strings.Repeat("1", 64)
		dest, err := run(t, serve(t, other), other)
		if err == nil {
			t.Fatal("want reject, got accept")
		}
		// Nothing unverified is unpacked.
		if _, statErr := os.Stat(filepath.Join(dest, "gems")); !os.IsNotExist(statErr) {
			t.Errorf("want no tree after a failed verification, stat says %v", statErr)
		}
	})
}

// writeGem builds a .gem file with the given gemspec YAML and data files.
func writeGem(t *testing.T, gemspec string, files map[string]string) string {
	t.Helper()

	var data bytes.Buffer
	tw := tar.NewWriter(&data)
	for name, content := range files {
		writeTarFile(t, tw, name, []byte(content))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	var gem bytes.Buffer
	gw := tar.NewWriter(&gem)
	writeTarFile(t, gw, "metadata.gz", gzipBytes(t, []byte("name: x\n"+gemspec)))
	writeTarFile(t, gw, "data.tar.gz", gzipBytes(t, data.Bytes()))
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "x.gem")
	if err := os.WriteFile(path, gem.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeTarFile(t *testing.T, tw *tar.Writer, name string, content []byte) {
	t.Helper()
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
}

func gzipBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
