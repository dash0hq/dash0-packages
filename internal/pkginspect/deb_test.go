// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package pkginspect

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

// tarMember returns a gzipped tar holding the given headers, in the shape
// readTarMember expects a .deb member to arrive in.
func tarMember(t *testing.T, headers ...*tar.Header) map[string][]byte {
	t.Helper()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, header := range headers {
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{"data.tar.gz": buf.Bytes()}
}

func TestReadTarMemberRejectsEntriesItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header *tar.Header
	}{
		{"hard link", &tar.Header{
			Typeflag: tar.TypeLink,
			Name:     "./usr/lib/opentelemetry/nodejs/register.js",
			Linkname: "./usr/lib/opentelemetry/nodejs/other.js",
			Mode:     0o644,
		}},
		{"PAX global header", &tar.Header{
			Typeflag: tar.TypeXGlobalHeader,
			Name:     "pax_global_header",
			PAXRecords: map[string]string{
				"comment": "irrelevant",
			},
		}},
		{"FIFO", &tar.Header{
			Typeflag: tar.TypeFifo,
			Name:     "./usr/lib/opentelemetry/nodejs/pipe",
			Mode:     0o644,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readTarMember(tarMember(t, tc.header), "data.tar")
			if err == nil {
				t.Fatal("want a refusal, got acceptance")
			}
			if !strings.Contains(err.Error(), "unsupported tar entry type") {
				t.Fatalf("want an unsupported-type refusal, got %v", err)
			}
		})
	}
}

func TestReadTarMemberAcceptsWhatPackagesContain(t *testing.T) {
	entries, err := readTarMember(tarMember(t,
		&tar.Header{Typeflag: tar.TypeDir, Name: "./usr/lib/opentelemetry/", Mode: 0o755},
		&tar.Header{Typeflag: tar.TypeReg, Name: "./usr/lib/opentelemetry/a.js", Mode: 0o644},
		&tar.Header{Typeflag: tar.TypeSymlink, Name: "./usr/lib/opentelemetry/b",
			Linkname: "a.js", Mode: 0o777},
	), "data.tar")
	if err != nil {
		t.Fatalf("want acceptance, got %v", err)
	}

	for name, want := range map[string]tarEntry{
		"./usr/lib/opentelemetry/":     {mode: 0o755, dir: true},
		"./usr/lib/opentelemetry/a.js": {mode: 0o644},
		"./usr/lib/opentelemetry/b":    {mode: 0o777, symlink: true},
	} {
		got, ok := entries[name]
		if !ok {
			t.Errorf("%s is missing", name)
			continue
		}
		if got.mode != want.mode || got.symlink != want.symlink || got.dir != want.dir {
			t.Errorf("%s: mode %04o symlink %v dir %v, want mode %04o symlink %v dir %v",
				name, got.mode, got.symlink, got.dir, want.mode, want.symlink, want.dir)
		}
	}
}

func TestOpenDebSeparatesDirectoriesFromFiles(t *testing.T) {
	deb, err := OpenDeb("../../build/packages/dash0-nodejs-autoinstrumentation_4.2.13-1_all.deb")
	if err != nil {
		t.Skipf("the Node.js package is not built: %v", err)
	}

	for _, f := range deb.Files {
		if _, ok := deb.DirModes[f]; ok {
			t.Errorf("%s is in both Files and DirModes", f)
		}
	}
	if len(deb.DirModes) == 0 {
		t.Error("no directory was recorded, so the readability check has nothing to assert")
	}
	if len(deb.Files) != len(deb.Modes)+len(deb.Symlinks) {
		t.Errorf("%d files, but %d modes and %d symlinks",
			len(deb.Files), len(deb.Modes), len(deb.Symlinks))
	}
}
