// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// PruneResult reports what a Prune removed.
type PruneResult struct {
	Files int
	Bytes int64
}

// Prune deletes every file under root whose name ends in one of the given
// suffixes, then removes directories the deletions left empty.
//
// Registry tarballs ship build-time material — source maps, type declarations —
// that the runtime never reads. Leaving it in costs an order of magnitude in
// package size, and unlike a language-registry install an OS package is
// downloaded by every host that installs it.
//
// Suffix matching is on the file name, not the path, so a suffix can never
// match a directory component and take a whole subtree with it.
func Prune(root string, suffixes ...string) (PruneResult, error) {
	var result PruneResult

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := d.Name()
		for _, suffix := range suffixes {
			if !strings.HasSuffix(name, suffix) {
				continue
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			result.Files++
			result.Bytes += info.Size()
			break
		}
		return nil
	})
	if err != nil {
		return result, err
	}

	return result, removeEmptyDirs(root)
}

// removeEmptyDirs removes every empty directory below root, depth first, so a
// directory emptied by removing its only child is itself removed. root survives
// even if it ends up empty.
func removeEmptyDirs(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// WalkDir visits parents before children, so reversing puts every child
	// ahead of its parent: a directory emptied by this loop is reconsidered.
	for _, dir := range slices.Backward(dirs) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			continue
		}
		if err := os.Remove(dir); err != nil {
			return err
		}
	}
	return nil
}
