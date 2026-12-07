// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Command build-packages creates the Dash0 auto-instrumentation DEB and RPM
// packages.
//
// The packaging rules come from open-telemetry/opentelemetry-packaging's
// packaging/builder; this command only supplies the Dash0 components and
// identity. Payloads are fetched from the language registries at build time
// and verified against the digests the registries publish.
//
// Usage:
//
//	go run ./cmd/build-packages -version 1.0.0 -arch amd64 -format deb -output build/packages
//	go run ./cmd/build-packages -version 1.0.0 -format all -component nodejs
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/components"
)

func main() {
	log.SetFlags(0)

	version := flag.String("version", "",
		"Override the package version. By default each component is versioned "+
			"from its own packaging/common/<component>/release.txt and revision.txt.")
	arch := flag.String("arch", "amd64", "Target architecture: "+strings.Join(components.Arches, " or "))
	format := flag.String("format", "all", "Package format: deb, rpm, or all")
	outputDir := flag.String("output", "build/packages", "Output directory for built packages")
	component := flag.String("component", "all",
		"Component to build: "+strings.Join(components.Names(), ", ")+", or all")
	packagingDir := flag.String("packaging-dir", "", "Path to packaging/ directory (auto-detected if empty)")

	flag.Parse()

	if !slices.Contains(components.Arches, *arch) {
		log.Fatalf("error: unknown architecture %q (expected %s)", *arch, strings.Join(components.Arches, " or "))
	}

	pkgDir := *packagingDir
	if pkgDir == "" {
		if _, err := os.Stat("packaging"); err != nil {
			log.Fatal("error: could not find packaging/ directory; use -packaging-dir")
		}
		pkgDir = "packaging"
	}
	pkgDir, err := filepath.Abs(pkgDir)
	if err != nil {
		log.Fatalf("error: %v", err)
	}

	if err := os.MkdirAll(*outputDir, 0o755); err != nil {
		log.Fatalf("error: creating output dir: %v", err)
	}
	absOutput, err := filepath.Abs(*outputDir)
	if err != nil {
		log.Fatalf("error: %v", err)
	}

	base := components.ApplyIdentity(builder.Config{
		Version:      strings.TrimPrefix(*version, "v"),
		Arch:         *arch,
		PackagingDir: pkgDir,
		OutputDir:    absOutput,
	})

	var formats []string
	switch *format {
	case "all":
		formats = []string{"deb", "rpm"}
	case "deb", "rpm":
		formats = []string{*format}
	default:
		log.Fatalf("error: unknown format %q (expected deb, rpm, or all)", *format)
	}

	comps := components.All
	if *component != "all" {
		c, ok := components.ByName(*component)
		if !ok {
			log.Fatalf("error: unknown component %q (expected %s, or all)",
				*component, strings.Join(components.Names(), ", "))
		}
		comps = []builder.Component{c}
	}

	for _, comp := range comps {
		cfg, err := components.WithVersion(base, comp)
		if err != nil {
			log.Fatalf("error: %v", err)
		}

		stage := comp.ContentsFunc
		var (
			contents files.Contents
			release  func()
			stageErr error
			staged   bool
		)
		comp.ContentsFunc = func(cfg builder.Config) (files.Contents, func(), error) {
			if !staged {
				contents, release, stageErr = stage(cfg)
				staged = true
			}
			return contents, nil, stageErr
		}

		for _, pkgFormat := range formats {
			fmt.Printf("Building %s: %s %s\n", pkgFormat, comp.PackageName,
				components.PackageVersion(cfg))
			outPath, err := builder.Build(cfg, pkgFormat, comp)
			if err != nil {
				if release != nil {
					release()
				}
				log.Fatalf("error building %s %s: %v", pkgFormat, comp.Name, err)
			}
			fmt.Printf("  -> %s\n", outPath)
		}

		if release != nil {
			release()
		}
	}

	fmt.Println("All packages built successfully")
}
