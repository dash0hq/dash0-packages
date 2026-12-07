// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

// TestReleaseAssetsArePinned checks that every GitHub release asset the build
// fetches, for every architecture, has a digest in release.txt, and that no
// digest is pinned for an asset nothing fetches.
func TestReleaseAssetsArePinned(t *testing.T) {
	var dotnetLabels []string
	for _, arch := range Arches {
		dotnetArch, err := dotnetArchName(arch)
		if err != nil {
			t.Fatal(err)
		}
		dotnetLabels = append(dotnetLabels, dotnetAssetLabel(dotnetArch))
	}

	for component, labels := range map[string][]string{
		dotnetName: dotnetLabels,
		javaName:   {javaAssetLabel},
	} {
		t.Run(component, func(t *testing.T) {
			pin, err := fetch.ReadReleasePin(filepath.Join("..", "..", "packaging", "common", component, "release.txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, label := range labels {
				if _, err := pin.AssetSHA256(label); err != nil {
					t.Error(err)
				}
			}
			for label := range pin.SHA256 {
				if !slices.Contains(labels, label) {
					t.Errorf("release.txt pins %q, which the build never fetches", label)
				}
			}
		})
	}
}
