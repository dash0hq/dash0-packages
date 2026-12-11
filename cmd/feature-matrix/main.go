// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Command feature-matrix writes docs/features.md from docs/features.yaml and
// the otel-config.yaml files under packaging/common.
//
// Edit features.yaml, never features.md: tests/ci fails when the two disagree.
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

	docsDir := flag.String("docs", "docs", "The directory holding features.yaml and features.md")
	commonDir := flag.String("common", "packaging/common", "The directory holding the language directories and their otel-config.yaml")
	flag.Parse()

	f, err := features.Load(filepath.Join(*docsDir, "features.yaml"), features.FileConfigs(*commonDir))
	if err != nil {
		log.Fatalf("error: %v", err)
	}
	outPath := filepath.Join(*docsDir, "features.md")
	rendered := f.Render()
	if current, err := os.ReadFile(outPath); err == nil && string(current) == rendered {
		return
	}
	if err := os.WriteFile(outPath, []byte(rendered), 0o644); err != nil {
		log.Fatalf("error: %v", err)
	}
	log.Printf("updated %s", outPath)
}
