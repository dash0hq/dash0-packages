// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

func TestWithParents(t *testing.T) {
	contents := withParents(files.Contents{
		builder.RegularFile("a", "/usr/lib/opentelemetry/python/glibc/x.py", 0o644),
		builder.Tree("t", "/usr/lib/opentelemetry/dotnet/glibc"),
		builder.Directory("/etc/opentelemetry/injector/conf.d"),
		builder.ConfigFile("c", "/etc/opentelemetry/injector/conf.d/python.conf"),
		builder.RegularFile("d", "/usr/share/doc/dash0-python-autoinstrumentation/README.md", 0o644),
		builder.RegularFile("m", "/usr/share/man/man8/opentelemetry-python.8.gz", 0o644),
	})

	var got []string
	for _, c := range contents {
		if c.Type == files.TypeDir {
			got = append(got, c.Destination)
		}
	}
	want := []string{
		// Declared by the caller, so not added a second time.
		"/etc/opentelemetry/injector/conf.d",
		"/etc/opentelemetry",
		"/etc/opentelemetry/injector",
		"/usr/lib/opentelemetry",
		"/usr/lib/opentelemetry/dotnet",
		"/usr/lib/opentelemetry/python",
		"/usr/lib/opentelemetry/python/glibc",
		"/usr/share/doc/dash0-python-autoinstrumentation",
		// Not owned by filesystem on Amazon Linux 2023.
		"/usr/share/man/man8",
	}
	if !slices.Equal(got, want) {
		t.Errorf("directories = %q, want %q", got, want)
	}
}

// TestWithParentsPerFormat checks that a parent reaches only the formats whose
// entries need it, and that a directory declared for one format is still
// declared for the other.
func TestWithParentsPerFormat(t *testing.T) {
	contents := withParents(files.Contents{
		forPackager("deb", builder.Directory("/usr/lib/opentelemetry/x")),
		forPackager("rpm", builder.RegularFile("l", "/usr/share/licenses/dash0-x/LICENSE", 0o644)),
		forPackager("rpm", builder.RegularFile("f", "/usr/lib/opentelemetry/x/f", 0o644)),
	})

	got := map[string]string{}
	for _, c := range contents[3:] {
		got[c.Destination] = c.Packager
	}
	want := map[string]string{
		"/usr/share/licenses/dash0-x": "rpm",
		"/usr/lib/opentelemetry/x":    "rpm",
		// The parent of a directory in each format.
		"/usr/lib/opentelemetry": "",
	}
	if !maps.Equal(got, want) {
		t.Errorf("added directories = %v, want %v", got, want)
	}
}

// A relative destination is installed relative to /, so it must yield the same
// directories as the absolute one, and never claim /usr, /usr/lib or ".".
func TestWithParentsRelativeDestination(t *testing.T) {
	contents := withParents(files.Contents{
		builder.RegularFile("f", "usr/lib/opentelemetry/x/f", 0o644),
	})

	var got []string
	for _, c := range contents {
		if c.Type == files.TypeDir {
			got = append(got, c.Destination)
		}
	}
	want := []string{"/usr/lib/opentelemetry", "/usr/lib/opentelemetry/x"}
	if !slices.Equal(got, want) {
		t.Errorf("directories = %q, want %q", got, want)
	}
}

func TestDecorateAllWrapsEveryComponent(t *testing.T) {
	stub := func(name string) builder.Component {
		return builder.Component{
			Name: name,
			ContentsFunc: func(builder.Config) (files.Contents, func(), error) {
				return files.Contents{
					builder.RegularFile("f", "/usr/lib/opentelemetry/"+name+"/f", 0o644),
				}, func() {}, nil
			},
		}
	}

	for _, comp := range decorateAll([]builder.Component{stub("a"), stub("b")}, ownParents) {
		contents, _, err := comp.ContentsFunc(builder.Config{})
		if err != nil {
			t.Fatal(err)
		}
		var dirs []string
		for _, c := range contents {
			if c.Type == files.TypeDir {
				dirs = append(dirs, c.Destination)
			}
		}
		want := []string{"/usr/lib/opentelemetry", "/usr/lib/opentelemetry/" + comp.Name}
		if !slices.Equal(dirs, want) {
			t.Errorf("%s: directories = %q, want %q", comp.Name, dirs, want)
		}
	}
}

func TestCheckSingleFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		content *files.Content
		wantErr bool
	}{
		{"regular file", builder.RegularFile(file, "/usr/lib/opentelemetry/x/f", 0o644), false},
		{"config file", builder.ConfigFile(file, "/etc/opentelemetry/x/f"), false},
		{"tree", builder.Tree(dir, "/usr/lib/opentelemetry/x"), false},
		{"directory entry", builder.Directory("/etc/opentelemetry/x"), false},
		{"glob source", builder.RegularFile(filepath.Join(dir, "*"), "/usr/lib/opentelemetry/x/", 0o644), true},
		{"directory source", builder.RegularFile(dir, "/usr/lib/opentelemetry/x", 0o644), true},
		{"directory config source", builder.ConfigFile(dir, "/etc/opentelemetry/x"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkSingleFiles(files.Contents{tc.content})
			if gotErr := err != nil; gotErr != tc.wantErr {
				t.Errorf("checkSingleFiles() error = %v, want error %t", err, tc.wantErr)
			}
		})
	}
}
