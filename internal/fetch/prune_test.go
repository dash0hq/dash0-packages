// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"os"
	"path/filepath"
	"testing"
)

// tree writes a set of relative paths under root, creating parents as needed.
func tree(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return err == nil
}

func TestPruneRemovesMatchingFiles(t *testing.T) {
	root := t.TempDir()
	tree(t, root,
		"pkg/index.js",
		"pkg/index.js.map",
		"pkg/index.d.ts",
		"pkg/index.d.ts.map",
		"pkg/README.md",
	)

	result, err := Prune(root, ".map", ".d.ts")
	if err != nil {
		t.Fatal(err)
	}
	if result.Files != 3 {
		t.Fatalf("removed %d files, want 3", result.Files)
	}
	if result.Bytes == 0 {
		t.Fatal("reported 0 bytes freed")
	}

	for _, kept := range []string{"pkg/index.js", "pkg/README.md"} {
		if !exists(t, filepath.Join(root, kept)) {
			t.Errorf("%s was removed, want kept", kept)
		}
	}
	for _, gone := range []string{"pkg/index.js.map", "pkg/index.d.ts", "pkg/index.d.ts.map"} {
		if exists(t, filepath.Join(root, gone)) {
			t.Errorf("%s survived, want removed", gone)
		}
	}
}

func TestPruneMatchesFileNamesNotPathComponents(t *testing.T) {
	// A suffix that happens to match a directory name must not take the whole
	// subtree with it.
	root := t.TempDir()
	tree(t, root, "src.map/keep.js", "other.js")

	if _, err := Prune(root, ".map"); err != nil {
		t.Fatal(err)
	}

	if !exists(t, filepath.Join(root, "src.map", "keep.js")) {
		t.Fatal("a directory matching the suffix was removed")
	}
}

func TestPruneRemovesDirectoriesItEmpties(t *testing.T) {
	root := t.TempDir()
	tree(t, root,
		"pkg/maps/a.js.map",
		"pkg/maps/nested/b.js.map",
		"pkg/keep/c.js",
	)

	if _, err := Prune(root, ".map"); err != nil {
		t.Fatal(err)
	}

	if exists(t, filepath.Join(root, "pkg", "maps")) {
		t.Error("pkg/maps survived, want removed with its contents")
	}
	if !exists(t, filepath.Join(root, "pkg", "keep", "c.js")) {
		t.Error("pkg/keep/c.js was removed, want kept")
	}
}

func TestPruneKeepsRootWhenEmptied(t *testing.T) {
	root := t.TempDir()
	tree(t, root, "only.js.map")

	if _, err := Prune(root, ".map"); err != nil {
		t.Fatal(err)
	}

	if !exists(t, root) {
		t.Fatal("root was removed")
	}
}

func TestPruneWithNoSuffixesChangesNothing(t *testing.T) {
	root := t.TempDir()
	tree(t, root, "pkg/index.js")

	result, err := Prune(root)
	if err != nil {
		t.Fatal(err)
	}
	if result.Files != 0 {
		t.Fatalf("removed %d files, want 0", result.Files)
	}
	if !exists(t, filepath.Join(root, "pkg", "index.js")) {
		t.Fatal("file removed with no suffixes given")
	}
}
