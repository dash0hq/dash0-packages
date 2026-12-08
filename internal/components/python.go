// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

const (
	pythonName        = "python"
	pythonPackageName = "dash0-python-autoinstrumentation"
	// pythonDistribution is the PyPI package this component installs.
	pythonDistribution = "dash0-opentelemetry"
)

// bootstrapInWheel is where the distribution ships its injector entry point.
// The wrapper this package installs executes it from there.
var bootstrapInWheel = filepath.Join("dash0", "opentelemetry", "injector", "sitecustomize.py")

var manifestInWheel = filepath.Join("dash0", "opentelemetry", "injector", "all-dependencies.txt")

// Python is the dash0-python-autoinstrumentation package.
//
// Not Noarch: the resolved closure still contains one compiled wheel, psutil.
// It is built against the stable ABI, so the package is per-architecture but
// not per-interpreter-version.
var Python = builder.Component{
	Name:         pythonName,
	PackageName:  pythonPackageName,
	Description:  "Dash0 OpenTelemetry Python Auto-Instrumentation",
	Relations:    replaces(pythonName),
	ContentsFunc: pythonContents,
}

func pythonContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-python-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	commonDir := commonDir(cfg, pythonName)

	pinned, err := fetch.ReadPinnedVersion(filepath.Join(commonDir, "release.txt"))
	if err != nil {
		return nil, cleanup, err
	}
	version, err := fetch.ContentVersion(pinned)
	if err != nil {
		return nil, cleanup, fmt.Errorf("python: %w", err)
	}

	// The tree lands in a python/ subdirectory so the staging root can also
	// hold the generated man page without it ending up in the package.
	treeDir := filepath.Join(staging, "python")

	ctx, cancel := context.WithTimeout(context.Background(), fetch.DefaultTimeout)
	defer cancel()

	pyyamlVersion, err := fetch.ReadPinnedVersion(filepath.Join(commonDir, "pyyaml.txt"))
	if err != nil {
		return nil, cleanup, err
	}

	requirement := pythonDistribution + "[pinned]==" + version
	constraint := "pyyaml==" + pyyamlVersion
	fmt.Printf("  Installing %s for linux/%s (py%s) via pip, with %s\n",
		requirement, cfg.Arch, fetch.TargetPythonVersion, constraint)
	if err := fetch.PyPI(ctx, fetch.PyPIOptions{
		Requirements: []string{requirement},
		Constraints:  []string{constraint},
		Arch:         cfg.Arch,
		DestDir:      treeDir,
	}); err != nil {
		return nil, cleanup, fmt.Errorf("fetching %s: %w", requirement, err)
	}

	// Fail here rather than ship a tree whose entry point silently does
	// nothing: the wrapper needs the vendored bootstrap to exist beside it.
	if _, err := os.Stat(filepath.Join(treeDir, bootstrapInWheel)); err != nil {
		return nil, cleanup, fmt.Errorf(
			"%s %s does not ship %s, which the installed sitecustomize.py executes: %w",
			pythonDistribution, version, bootstrapInWheel, err)
	}

	// sitecustomize.py reports which package instrumented the process, so the
	// name and version have to be baked in at build time.
	if err := expandTemplate(
		filepath.Join(commonDir, "sitecustomize.py"),
		filepath.Join(treeDir, "sitecustomize.py"),
		map[string]string{
			"PACKAGE_NAME":    pythonPackageName,
			"PACKAGE_VERSION": PackageVersion(cfg),
		}); err != nil {
		return nil, cleanup, err
	}

	// The distribution's startup checks read this to detect an application
	// dependency whose version conflicts with one shipped here.
	manifest, err := os.ReadFile(filepath.Join(treeDir, manifestInWheel))
	if err != nil {
		return nil, cleanup, fmt.Errorf(
			"%s %s does not ship %s, which the installed sitecustomize.py reads at startup: %w",
			pythonDistribution, version, manifestInWheel, err)
	}
	if err := os.WriteFile(filepath.Join(treeDir, "all-dependencies.txt"), manifest, 0o644); err != nil {
		return nil, cleanup, err
	}
	fmt.Printf("  Copied %s (%d bytes)\n", manifestInWheel, len(manifest))

	manPage, err := builder.GenerateManPage(cfg, staging,
		filepath.Join(commonDir, "opentelemetry-python.8.tmpl"))
	if err != nil {
		return nil, cleanup, err
	}

	return files.Contents{
		// glibc, not the prefix: the injector appends the libc flavour to the
		// prefix named in the drop-in.
		builder.Tree(treeDir, pythonInstallDir+"/glibc"),
		// A regular file: dpkg keeps a conffile through remove, and a drop-in
		// left naming a deleted agent makes the injector log an error in every
		// process until a purge. Operators override it with their own conf.d
		// file instead.
		builder.RegularFile(filepath.Join(commonDir, "injector.conf"),
			injectorConfigDir+"/conf.d/python.conf", 0o644),
		// The distribution reads it whenever OTEL_CONFIG_FILE is unset or
		// empty. A conffile so that an edited copy survives a package upgrade.
		builder.ConfigFile(filepath.Join(commonDir, "otel-config.yaml"),
			pythonConfigDir+"/otel-config.yaml"),
		// Installed at the upstream man page path, which this package owns by
		// replacing the upstream one, so `man opentelemetry-python` keeps
		// working across a swap.
		builder.RegularFile(manPage, "/usr/share/man/man8/opentelemetry-python.8.gz", 0o644),
		builder.RegularFile(filepath.Join(commonDir, "README.md"),
			"/usr/share/doc/"+pythonPackageName+"/README.md", 0o644),
	}, cleanup, nil
}
