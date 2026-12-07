// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

const (
	injectorName        = "injector"
	injectorPackageName = "dash0-injector"

	injectorRepo = "https://github.com/open-telemetry/opentelemetry-injector.git"

	// allowedEnvVarPrefixes is the whole reason this package exists.
	//
	// The injector applies default_env.conf to instrumented processes, but only
	// for variables whose names carry one of these prefixes, fixed at compile
	// time. Upstream's build allows OTEL_ alone, so a distribution configured
	// through vendor-prefixed variables cannot be configured through the
	// injector at all. Adding DASH0_ is a one-flag change to a build we
	// otherwise leave exactly as upstream ships it.
	allowedEnvVarPrefixes = "OTEL_,DASH0_"
)

// Injector is the dash0-injector package: upstream's injector, built with the
// Dash0 environment variable prefix allowed.
//
// Not Noarch: the payload is a compiled shared library.
var Injector = builder.Component{
	Name:        injectorName,
	PackageName: injectorPackageName,
	Description: "OpenTelemetry LD_PRELOAD-based automatic instrumentation injector (Dash0 build)",
	Relations:   dependsOnKeyring(displaces("opentelemetry-injector")),
	PostInstall: "postinstall-injector.sh",
	PreRemove:   "preuninstall-injector.sh",
	// There is deliberately no %posttrans here, and it costs something.
	//
	// On an rpm swap driven by Obsoletes, rpm runs our %post first and only then
	// erases the upstream injector, whose %preun strips the /etc/ld.so.preload
	// entry we just wrote. The result installs cleanly and instruments nothing.
	// Repeating the postinstall as %posttrans fixes it, because %posttrans runs
	// after every erasure in the transaction.
	//
	// It is left out because %posttrans is RPM-only — dpkg has no equivalent, and
	// needs none, since it erases before it configures — so carrying it would mean
	// a hook that exists in one format and not the other, and an upstream builder
	// API field whose only user is this line. Nobody has upstream's injector
	// installed to swap away from, so the window it protects is empty. See the
	// swap limitation in packaging/common/injector/README.md, which documents the
	// behaviour and the remedy for anyone who does hit it.
	ContentsFunc: injectorContents,
}

func injectorContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-injector-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	common := commonDir(cfg, injectorName)

	soPath, err := buildInjector(cfg, common, staging)
	if err != nil {
		return nil, cleanup, err
	}

	manPage, err := builder.GenerateManPage(cfg, staging,
		filepath.Join(common, "opentelemetry-injector.8.tmpl"))
	if err != nil {
		return nil, cleanup, err
	}

	return files.Contents{
		builder.RegularFile(soPath, injectorInstallDir+"/libotelinject.so", 0o755),
		// Both are conffiles: they are the operator's, and an upgrade must not
		// silently discard an edit.
		builder.ConfigFile(filepath.Join(common, "injector.conf"),
			injectorConfigDir+"/injector.conf"),
		builder.ConfigFile(filepath.Join(common, "default_env.conf"),
			injectorConfigDir+"/default_env.conf"),
		// Declared explicitly because the injector ships it empty, so
		// ownParents has no file in it to derive it from. The language
		// packages fill it and own it too, so it goes when the last one goes.
		builder.Directory(injectorConfigDir + "/conf.d"),
		builder.RegularFile(manPage, "/usr/share/man/man8/opentelemetry-injector.8.gz", 0o644),
		builder.RegularFile(filepath.Join(common, "README.md"),
			"/usr/share/doc/"+injectorPackageName+"/README.md", 0o644),
	}, cleanup, nil
}

// buildInjector compiles libotelinject.so from a pinned upstream commit and
// returns its path.
func buildInjector(cfg builder.Config, common, staging string) (string, error) {
	ref, err := fetch.ReadPinnedVersion(filepath.Join(common, "git-ref.txt"))
	if err != nil {
		return "", fmt.Errorf("injector: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetch.DefaultTimeout)
	defer cancel()

	src := filepath.Join(staging, "src")
	fmt.Printf("  Fetching opentelemetry-injector %s\n", ref)
	commit, err := fetch.Git(ctx, fetch.GitOptions{
		Repo:    injectorRepo,
		Ref:     ref,
		DestDir: src,
	})
	if err != nil {
		return "", fmt.Errorf("injector source: %w", err)
	}
	// A ref can move; the commit it resolved to is what actually went in, so
	// say so rather than leaving the build log ambiguous.
	if commit != ref {
		fmt.Printf("  Resolved %s to %s\n", ref, commit)
	}

	// The Zig version is the source's to choose, not ours, so it is read from
	// the checkout rather than pinned separately where the two could drift.
	zigVersion, err := readZigVersion(filepath.Join(src, "zig-version"))
	if err != nil {
		return "", err
	}

	fmt.Printf("  Using Zig %s\n", zigVersion)
	zig, err := fetch.Zig(ctx, fetch.ZigOptions{
		Version:  zigVersion,
		CacheDir: toolchainCacheDir(cfg),
	})
	if err != nil {
		return "", fmt.Errorf("injector toolchain: %w", err)
	}

	fmt.Printf("  Building libotelinject.so for %s with prefixes %s\n", cfg.Arch, allowedEnvVarPrefixes)
	build := exec.CommandContext(ctx, zig, "build",
		"-Dcpu-arch="+cfg.Arch,
		"-Dallowed-env-var-prefixes="+allowedEnvVarPrefixes)
	build.Dir = src
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("building injector: %s: %w", out, err)
	}

	// build.zig copies the artifact here as its default step.
	soPath := filepath.Join(src, "so", "libotelinject.so")
	if _, err := os.Stat(soPath); err != nil {
		return "", fmt.Errorf("injector build produced no %s: %w", soPath, err)
	}
	return soPath, nil
}

// readZigVersion reads the ZIG_VERSION assignment from the injector's
// zig-version file.
func readZigVersion(path string) (string, error) {
	line, err := fetch.ReadPinnedVersion(path)
	if err != nil {
		return "", fmt.Errorf("injector zig-version: %w", err)
	}
	const prefix = "ZIG_VERSION="
	if len(line) <= len(prefix) || line[:len(prefix)] != prefix {
		return "", fmt.Errorf("injector zig-version: expected %sX.Y.Z, got %q", prefix, line)
	}
	return line[len(prefix):], nil
}

// toolchainCacheDir holds downloaded build toolchains. It sits beside the
// output rather than in a temporary directory so a rebuild does not download
// 50 MB of compiler again.
func toolchainCacheDir(cfg builder.Config) string {
	return filepath.Join(filepath.Dir(cfg.OutputDir), "toolchains")
}
