// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Command feature-matrix writes the "Features by language" section of
// packaging/common/README.md from packaging/common/features.yaml.
//
// Edit features.yaml, never the section itself: tests/ci fails when the
// section and the file disagree.
//
// Usage:
//
//	go run ./cmd/feature-matrix
package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"

	"github.com/dash0hq/dash0-packages/internal/features"
)

func main() {
	log.SetFlags(0)

	commonDir := flag.String("common", "packaging/common", "The directory holding features.yaml, README.md and the language directories")
	flag.Parse()

	featuresPath := filepath.Join(*commonDir, "features.yaml")
	readmePath := filepath.Join(*commonDir, "README.md")
	f, err := features.Load(featuresPath, features.FileConfigs(*commonDir))
	if err != nil {
		log.Fatalf("error: %v", err)
	}
	readme, err := os.ReadFile(readmePath)
	if err != nil {
		log.Fatalf("error: %v", err)
	}
	updated, err := features.Splice(string(readme), f.Render())
	if err != nil {
		log.Fatalf("error: %s: %v", readmePath, err)
	}
	if updated == string(readme) {
		return
	}
	if err := os.WriteFile(readmePath, []byte(updated), 0o644); err != nil {
		log.Fatalf("error: %v", err)
	}
	log.Printf("updated %s", readmePath)
}
