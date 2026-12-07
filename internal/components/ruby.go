// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

const (
	rubyName        = "ruby"
	rubyPackageName = "dash0-ruby-autoinstrumentation"
	// rubyDistribution is the gem this component installs.
	rubyDistribution = "dash0-opentelemetry"

	rubyRepo = "https://github.com/dash0hq/opentelemetry-ruby-distribution.git"

	// rubyEntryFile is the file the injector requires via RUBYOPT, at a path
	// fixed by its packaging contract.
	rubyEntryFile = "opentelemetry-auto-instrumentation.rb"
)

// rubyExcludedGems are left out of the bundled tree.
//
// google-protobuf declares bigdecimal as a runtime dependency, but its prebuilt
// variants never load it, and bigdecimal itself only ships as source that
// compiles a native extension. protocolbuffers/protobuf#28928 drops the
// dependency; remove this once a release carrying it is pinned.
var rubyExcludedGems = []string{"bigdecimal"}

// rubyVersionAssignment matches the VERSION constant in the distribution's
// version.rb.
var rubyVersionAssignment = regexp.MustCompile(`(?m)^\s*VERSION\s*=\s*['"]([^'"]+)['"]`)

// Ruby is the dash0-ruby-autoinstrumentation package.
//
// Not Noarch: the closure contains google-protobuf, which ships its native
// extension prebuilt per architecture.
var Ruby = builder.Component{
	Name:         rubyName,
	PackageName:  rubyPackageName,
	Description:  "Dash0 OpenTelemetry Ruby Auto-Instrumentation",
	Relations:    replaces(rubyName),
	ContentsFunc: rubyContents,
}

func rubyContents(cfg builder.Config) (files.Contents, func(), error) {
	staging, err := os.MkdirTemp("", "dash0-ruby-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(staging) }

	commonDir := commonDir(cfg, rubyName)

	ref, err := fetch.ReadPinnedVersion(filepath.Join(commonDir, "git-ref.txt"))
	if err != nil {
		return nil, cleanup, fmt.Errorf("ruby: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetch.DefaultTimeout)
	defer cancel()

	src := filepath.Join(staging, "src")
	fmt.Printf("  Fetching opentelemetry-ruby-distribution %s\n", ref)
	commit, err := fetch.Git(ctx, fetch.GitOptions{Repo: rubyRepo, Ref: ref, DestDir: src})
	if err != nil {
		return nil, cleanup, fmt.Errorf("ruby distribution source: %w", err)
	}
	if commit != ref {
		fmt.Printf("  Resolved %s to %s\n", ref, commit)
	}

	// The tree lands in a ruby/ subdirectory so the staging root can also hold
	// the generated man page without it ending up in the package.
	treeDir := filepath.Join(staging, "ruby")

	// The distribution's packaging lockfile pins the closure it is tested with,
	// so it is read from the same checkout rather than resolved here.
	lockfile := filepath.Join(src, "packaging", "Gemfile.lock")
	fmt.Printf("  Installing the gems pinned by %s for linux/%s\n", filepath.Join("packaging", "Gemfile.lock"), cfg.Arch)
	gems, err := fetch.RubyGems(ctx, fetch.RubyGemsOptions{
		Lockfile: lockfile,
		Arch:     cfg.Arch,
		Exclude:  rubyExcludedGems,
		DestDir:  treeDir,
	})
	if err != nil {
		return nil, cleanup, fmt.Errorf("fetching the %s gem closure: %w", rubyDistribution, err)
	}
	fmt.Printf("  Bundled %d gems\n", len(gems))

	distroDir, err := stageRubyDistribution(src, treeDir)
	if err != nil {
		return nil, cleanup, err
	}

	// The entry file reports which package instrumented the process, so the
	// name and version have to be baked in at build time.
	if err := expandTemplate(
		filepath.Join(commonDir, rubyEntryFile),
		filepath.Join(treeDir, rubyEntryFile),
		map[string]string{
			"PACKAGE_NAME":    rubyPackageName,
			"PACKAGE_VERSION": PackageVersion(cfg),
			"DISTRIBUTION":    distroDir,
		}); err != nil {
		return nil, cleanup, err
	}

	manPage, err := builder.GenerateManPage(cfg, staging,
		filepath.Join(commonDir, "opentelemetry-ruby.8.tmpl"))
	if err != nil {
		return nil, cleanup, err
	}

	return files.Contents{
		// glibc, not the prefix: the injector appends the libc flavour to the
		// prefix named in the drop-in.
		builder.Tree(treeDir, rubyInstallDir+"/glibc"),
		// A regular file: dpkg keeps a conffile through remove, and a drop-in
		// left naming a deleted agent makes the injector log an error in every
		// process until a purge. Operators override it with their own conf.d
		// file instead.
		builder.RegularFile(filepath.Join(commonDir, "injector.conf"),
			injectorConfigDir+"/conf.d/ruby.conf", 0o644),
		// Read whenever OTEL_CONFIG_FILE is unset or empty. As a conffile, an
		// operator's edits survive upgrades.
		builder.ConfigFile(filepath.Join(commonDir, "otel-config.yaml"),
			rubyConfigDir+"/otel-config.yaml"),
		builder.RegularFile(manPage, "/usr/share/man/man8/opentelemetry-ruby.8.gz", 0o644),
		builder.RegularFile(filepath.Join(commonDir, "README.md"),
			"/usr/share/doc/"+rubyPackageName+"/README.md", 0o644),
	}, cleanup, nil
}

// stageRubyDistribution copies the distribution's lib directory from a checkout
// into treeDir/gems/<name>-<version>, the layout an installed gem has, and
// returns that directory's name.
//
// The distribution is pure Ruby and loads by absolute path, so its lib
// directory is all the injected tree needs.
func stageRubyDistribution(src, treeDir string) (string, error) {
	versionFile := filepath.Join(src, "lib", "dash0", "opentelemetry", "version.rb")
	data, err := os.ReadFile(versionFile)
	if err != nil {
		return "", fmt.Errorf("reading the %s version: %w", rubyDistribution, err)
	}
	match := rubyVersionAssignment.FindSubmatch(data)
	if match == nil {
		return "", fmt.Errorf("%s assigns no VERSION", versionFile)
	}

	name := rubyDistribution + "-" + string(match[1])
	dest := filepath.Join(treeDir, "gems", name, "lib")
	if err := os.CopyFS(dest, os.DirFS(filepath.Join(src, "lib"))); err != nil {
		return "", fmt.Errorf("staging %s: %w", name, err)
	}

	if _, err := os.Stat(filepath.Join(dest, rubyDistribution+".rb")); err != nil {
		return "", fmt.Errorf("%s ships no entry point %s.rb: %w", name, rubyDistribution, err)
	}
	return name, nil
}
