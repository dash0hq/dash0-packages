// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

var repoConfig = builder.Config{PackagingDir: filepath.Join("..", "..", "packaging")}

// TestEveryComponentHasCopyright renders the copyright file of every
// component, which fails for one without its own paragraph, and checks that
// each source appears in it unchanged.
func TestEveryComponentHasCopyright(t *testing.T) {
	for _, comp := range All {
		t.Run(comp.Name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "copyright")
			if err := writeCopyright(repoConfig, comp.Name, dst); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			for _, src := range copyrightSources(repoConfig, comp.Name) {
				want, err := os.ReadFile(src)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Contains(got, want) {
					t.Errorf("copyright does not contain %s", src)
				}
			}
		})
	}
}

func TestLicenseFilesExist(t *testing.T) {
	for _, c := range licenseFiles(repoConfig, "dash0-x", "") {
		if c.Packager == "deb" {
			continue // the rendered copyright, checked above
		}
		if _, err := os.Stat(c.Source); err != nil {
			t.Errorf("%s: %v", c.Destination, err)
		}
	}
}

func TestNoticeFileOverrides(t *testing.T) {
	notice := filepath.Join(t.TempDir(), "NOTICE")
	if err := os.WriteFile(notice, []byte("a vendor notice\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := repoConfig
	cfg.NoticeFile = notice

	for _, c := range licenseFiles(cfg, "dash0-x", "") {
		if c.Destination == "/usr/share/licenses/dash0-x/NOTICE" && c.Source != notice {
			t.Errorf("rpm NOTICE comes from %s, want %s", c.Source, notice)
		}
	}

	dst := filepath.Join(t.TempDir(), "copyright")
	if err := writeCopyright(cfg, "injector", dst); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); !bytes.Contains(got, []byte("a vendor notice")) {
		t.Errorf("copyright does not include the configured NOTICE:\n%s", got)
	}
}

// TestLicenseDirsPerFormat checks that each license directory reaches only the
// format that fills it: Debian has no /usr/share/licenses, and copyright is the
// only file here in the doc directory.
func TestLicenseDirsPerFormat(t *testing.T) {
	contents := withParents(licenseFiles(builder.Config{PackagingDir: "/pkg"}, "dash0-x", "/tmp/copyright"))

	got := map[string]string{}
	for _, c := range contents {
		if c.Type == files.TypeDir {
			got[c.Destination] = c.Packager
		}
	}
	want := map[string]string{
		"/usr/share/doc/dash0-x":      "deb",
		"/usr/share/licenses/dash0-x": "rpm",
	}
	if len(got) != len(want) {
		t.Fatalf("directories are %v, want %v", got, want)
	}
	for dir, packager := range want {
		if p, ok := got[dir]; !ok || p != packager {
			t.Errorf("directory %s has packager %q (declared: %v), want %q", dir, p, ok, packager)
		}
	}
}
