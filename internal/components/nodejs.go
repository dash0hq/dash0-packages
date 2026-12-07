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
	nodejsName        = "nodejs"
	nodejsPackageName = "dash0-nodejs-autoinstrumentation"
	// nodejsDistribution is the npm package this component installs.
	nodejsDistribution = "@dash0/opentelemetry"
)

// Nodejs is the dash0-nodejs-autoinstrumentation package.
//
// Noarch: the bundled tree is pure JavaScript. npm install runs with
// --ignore-scripts, so no native addon is ever built into it.
var Nodejs = builder.Component{
	Name:         nodejsName,
	PackageName:  nodejsPackageName,
	Description:  "Dash0 OpenTelemetry Node.js Auto-Instrumentation",
	Noarch:       true,
	Relations:    replaces(nodejsName),
	ContentsFunc: nodejsContents,
}

func nodejsContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-nodejs-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	commonDir := commonDir(cfg, nodejsName)

	pinned, err := fetch.ReadPinnedVersion(filepath.Join(commonDir, "release.txt"))
	if err != nil {
		return nil, cleanup, err
	}
	version, err := fetch.ContentVersion(pinned)
	if err != nil {
		return nil, cleanup, fmt.Errorf("nodejs: %w", err)
	}

	// register.js reports which package instrumented the process, so the name
	// and version have to be baked in at build time.
	registerJS := filepath.Join(staging, "register.js")
	if err := expandTemplate(filepath.Join(commonDir, "register.js"), registerJS, map[string]string{
		"PACKAGE_NAME":    nodejsPackageName,
		"PACKAGE_VERSION": PackageVersion(cfg),
	}); err != nil {
		return nil, cleanup, err
	}

	// The tree lands in a nodejs/ subdirectory so the staging root can also
	// hold the generated man page without it ending up in the package.
	treeDir := filepath.Join(staging, "nodejs")

	ctx, cancel := context.WithTimeout(context.Background(), fetch.DefaultTimeout)
	defer cancel()

	fmt.Printf("  Installing %s@%s via npm\n", nodejsDistribution, version)
	if err := fetch.NPM(ctx, fetch.NPMOptions{
		Package: nodejsDistribution,
		Version: version,
		DestDir: treeDir,
	}); err != nil {
		return nil, cleanup, fmt.Errorf("fetching %s: %w", nodejsDistribution, err)
	}

	// Source maps and type declarations are two thirds of what npm installs and
	// none of what Node executes. Stack traces from inside the instrumentation
	// lose their original line numbers under --enable-source-maps; that is a
	// fair trade for not shipping 150 MB to every host.
	pruned, err := fetch.Prune(treeDir, ".map", ".d.ts", ".d.mts", ".d.cts")
	if err != nil {
		return nil, cleanup, fmt.Errorf("pruning build-time files: %w", err)
	}
	fmt.Printf("  Pruned %d build-time files (%d MiB)\n", pruned.Files, pruned.Bytes>>20)

	manPage, err := builder.GenerateManPage(cfg, staging,
		filepath.Join(commonDir, "opentelemetry-nodejs.8.tmpl"))
	if err != nil {
		return nil, cleanup, err
	}

	return files.Contents{
		builder.Tree(treeDir, nodejsInstallDir),
		builder.RegularFile(registerJS, nodejsInstallDir+"/register.js", 0o644),
		// A regular file: dpkg keeps a conffile through remove, and a drop-in
		// left naming a deleted agent makes the injector log an error in every
		// process until a purge. Operators override it with their own conf.d
		// file instead.
		builder.RegularFile(filepath.Join(commonDir, "injector.conf"),
			injectorConfigDir+"/conf.d/nodejs.conf", 0o644),
		// The distribution reads it whenever OTEL_CONFIG_FILE is unset, at the
		// path upstream's package ships it. As a conffile, an operator's edits
		// survive upgrades.
		builder.ConfigFile(filepath.Join(commonDir, "otel-config.yaml"),
			nodejsConfigDir+"/otel-config.yaml"),
		// Installed at the upstream man page path, which this package owns by
		// replacing the upstream one, so `man opentelemetry-nodejs` keeps
		// working across a swap.
		builder.RegularFile(manPage, "/usr/share/man/man8/opentelemetry-nodejs.8.gz", 0o644),
		builder.RegularFile(filepath.Join(commonDir, "README.md"),
			"/usr/share/doc/"+nodejsPackageName+"/README.md", 0o644),
	}, cleanup, nil
}
