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
	dotnetName        = "dotnet"
	dotnetPackageName = "dash0-dotnet-autoinstrumentation"

	// The distribution publishes its tracer-home trees as GitHub release
	// assets rather than to a package registry, so this is the repository the
	// payload comes from.
	dotnetOwner = "dash0hq"
	dotnetRepo  = "opentelemetry-dotnet-distribution"
)

// Dash0 .NET is the one payload here that is neither a registry package nor a
// source build: it is a prebuilt tracer-home tree, one archive per
// architecture and libc flavour.
//
// Only glibc is bundled, which is what upstream's .NET package does too. The
// injector resolves the agent as <prefix>/<libc>, so a musl host would look
// for a musl/ directory and find nothing — and musl-based distributions
// install through apk, which this repository does not build.
const dotnetLibc = "glibc"

// requiredInTree lists the paths the injector resolves inside the extracted
// tree, relative to <prefix>/glibc. It refuses to inject when any of them is
// missing, so they are checked at build time instead: a package that installs
// cleanly and instruments nothing is the failure mode worth spending two stat
// calls on.
func requiredInTree(dotnetArch string) []string {
	return []string{
		"linux-" + dotnetArch + "/OpenTelemetry.AutoInstrumentation.Native.so",
		"net/OpenTelemetry.AutoInstrumentation.StartupHook.dll",
	}
}

// Dotnet is the dash0-dotnet-autoinstrumentation package.
//
// Not Noarch: the tree carries the CoreCLR profiler, a native shared object
// built per architecture.
var Dotnet = builder.Component{
	Name:         dotnetName,
	PackageName:  dotnetPackageName,
	Description:  "Dash0 OpenTelemetry .NET Auto-Instrumentation",
	Relations:    replaces(dotnetName),
	ContentsFunc: dotnetContents,
}

func dotnetContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-dotnet-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	commonDir := commonDir(cfg, dotnetName)

	pin, err := fetch.ReadReleasePin(filepath.Join(commonDir, "release.txt"))
	if err != nil {
		return nil, cleanup, fmt.Errorf("dotnet: %w", err)
	}
	tag, err := fetch.ContentVersion(pin.Version)
	if err != nil {
		return nil, cleanup, fmt.Errorf("dotnet: %w", err)
	}

	dotnetArch, err := dotnetArchName(cfg.Arch)
	if err != nil {
		return nil, cleanup, err
	}
	digest, err := pin.AssetSHA256(dotnetAssetLabel(dotnetArch))
	if err != nil {
		return nil, cleanup, fmt.Errorf("dotnet: %w", err)
	}

	// The tree lands in a dotnet/ subdirectory so the staging root can also
	// hold the downloaded archive and the generated man page without either
	// ending up in the package.
	treeDir := filepath.Join(staging, "dotnet")
	if err := os.MkdirAll(treeDir, 0o755); err != nil {
		return nil, cleanup, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetch.DefaultTimeout)
	defer cancel()

	asset := fmt.Sprintf("dash0-opentelemetry-dotnet-instrumentation-linux-%s.tar.gz", dotnetArch)
	archive := filepath.Join(staging, asset)

	fmt.Printf("  Downloading %s %s from %s/%s\n", asset, tag, dotnetOwner, dotnetRepo)
	if err := fetch.GitHubRelease(ctx, fetch.GitHubReleaseOptions{
		Owner:    dotnetOwner,
		Repo:     dotnetRepo,
		Tag:      tag,
		Asset:    asset,
		SHA256:   digest,
		DestFile: archive,
		Mode:     0o644,
		Token:    fetch.GitHubToken(),
	}); err != nil {
		return nil, cleanup, fmt.Errorf("fetching the .NET distribution: %w", err)
	}

	// The archive extracts flat — net/, linux-<arch>/, instrument.sh — which
	// is exactly the layout the injector expects under <prefix>/<libc>.
	if err := fetch.Untar(ctx, archive, treeDir); err != nil {
		return nil, cleanup, fmt.Errorf("extracting the .NET distribution: %w", err)
	}

	if err := requireTreeLayout(treeDir, dotnetArch); err != nil {
		return nil, cleanup, err
	}

	// Written into the tree, so it ships as part of it: package-owned and
	// replaced on every upgrade, like VERSION next to it.
	if err := os.WriteFile(filepath.Join(treeDir, dotnetResourceAttributesFile),
		[]byte(dotnetResourceAttributes(cfg)), 0o644); err != nil {
		return nil, cleanup, err
	}

	manPage, err := builder.GenerateManPage(cfg, staging,
		filepath.Join(commonDir, "opentelemetry-dotnet.8.tmpl"))
	if err != nil {
		return nil, cleanup, err
	}

	return files.Contents{
		// Under glibc/, not the prefix: the drop-in names the prefix and the
		// injector appends the libc flavour.
		builder.Tree(treeDir, dotnetInstallDir+"/"+dotnetLibc),
		// A regular file: dpkg keeps a conffile through remove, and a drop-in
		// left naming a deleted agent makes the injector log an error in every
		// process until a purge. Operators override it with their own conf.d
		// file instead.
		builder.RegularFile(filepath.Join(commonDir, "injector.conf"),
			injectorConfigDir+"/conf.d/dotnet.conf", 0o644),
		// The distribution reads it whenever OTEL_CONFIG_FILE is unset. As a
		// conffile, an operator's edits survive upgrades.
		builder.ConfigFile(filepath.Join(commonDir, "otel-config.yaml"),
			dotnetConfigDir+"/otel-config.yaml"),
		// Installed at the upstream man page path, which this package owns by
		// replacing the upstream one, so `man opentelemetry-dotnet` keeps
		// working across a swap.
		builder.RegularFile(manPage, "/usr/share/man/man8/opentelemetry-dotnet.8.gz", 0o644),
		builder.RegularFile(filepath.Join(commonDir, "README.md"),
			"/usr/share/doc/"+dotnetPackageName+"/README.md", 0o644),
	}, cleanup, nil
}

// dotnetResourceAttributesFile is read by the Dash0 .NET agent from its home
// directory (OTEL_DOTNET_AUTO_HOME) at startup, when present. The distribution
// documents the format: one key=value per line, values taken as written with
// no percent-decoding, and only dash0.* keys accepted. Its attributes win over
// the same keys in OTEL_RESOURCE_ATTRIBUTES or a configuration file.
//
// A CoreCLR profiler tree has no entry point of ours to add these the way the
// Node.js, Python and Ruby packages do, so the agent reads them from here.
const dotnetResourceAttributesFile = "dash0-resource-attributes.txt"

// dotnetResourceAttributes is the content of dotnetResourceAttributesFile.
func dotnetResourceAttributes(cfg builder.Config) string {
	return "# Written by the " + dotnetPackageName + " package; replaced on upgrade.\n" +
		"dash0.package.name=" + dotnetPackageName + "\n" +
		"dash0.package.version=" + PackageVersion(cfg) + "\n"
}

// dotnetAssetLabel names the digest of an architecture's archive in
// release.txt.
func dotnetAssetLabel(dotnetArch string) string {
	return "linux-" + dotnetArch
}

// dotnetArchName maps a build architecture to what .NET calls it, which is
// also what the release assets and the tree's native directory are named.
func dotnetArchName(arch string) (string, error) {
	switch arch {
	case "amd64":
		return "x64", nil
	case "arm64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("unsupported architecture for .NET: %s", arch)
	}
}

// requireTreeLayout fails the build when the extracted tree is not the shape
// the injector resolves against.
func requireTreeLayout(treeDir, dotnetArch string) error {
	for _, entry := range requiredInTree(dotnetArch) {
		if _, err := os.Stat(filepath.Join(treeDir, filepath.FromSlash(entry))); err != nil {
			return fmt.Errorf(
				"the .NET distribution archive does not contain %s, which the injector requires: %w",
				entry, err)
		}
	}
	return nil
}
