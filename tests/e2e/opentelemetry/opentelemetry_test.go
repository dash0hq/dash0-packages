// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package opentelemetry_test installs dash0-opentelemetry the way a customer
// does, by name and with the package manager's default settings, and checks
// that it brings in the injector and every Dash0 language package.
package opentelemetry_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"

	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const dir = "tests/e2e/opentelemetry"

// matrix covers every distribution version the README lists as supported,
// with each one's default settings, which install weak dependencies the way
// a customer following the install page gets them.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "debian:12"},
	{Format: "deb", BaseImage: "debian:13"},
	{Format: "deb", BaseImage: "ubuntu:22.04"},
	{Format: "deb", BaseImage: "ubuntu:24.04"},
	{Format: "deb", BaseImage: "ubuntu:26.04"},
	{Format: "rpm", BaseImage: "fedora:44"},
	{Format: "rpm", BaseImage: "fedora:45"},
	{Format: "rpm", BaseImage: "rockylinux:9"},
	{Format: "rpm", BaseImage: "rockylinux:10"},
	{Format: "rpm", BaseImage: "amazonlinux:2023"},
}

// required maps each package dash0-opentelemetry brings in whatever the
// weak dependency setting to the packaging/common component whose pins give
// its version.
var required = map[string]string{
	"dash0-opentelemetry": "opentelemetry",
	"dash0-injector":      "injector",
	"dash0-keyring":       "keyring",
}

// languages maps each package dash0-opentelemetry recommends to its
// component.
var languages = map[string]string{
	"dash0-dotnet-autoinstrumentation": "dotnet",
	"dash0-java-autoinstrumentation":   "java",
	"dash0-nodejs-autoinstrumentation": "nodejs",
	"dash0-python-autoinstrumentation": "python",
	"dash0-ruby-autoinstrumentation":   "ruby",
}

func TestDash0OpenTelemetry(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		container := startContainer(t, ctx, target, false)
		installed := installedPackages(t, ctx, container, target.Format)

		t.Run("brings in every Dash0 package at its pinned version", func(t *testing.T) {
			assertInstalledAtPins(t, installed, required)
			assertInstalledAtPins(t, installed, languages)
		})

		// Recommends, not Depends, is what lets a host drop a language it
		// does not run and keep dash0-opentelemetry.
		t.Run("a language can be removed without removing dash0-opentelemetry", func(t *testing.T) {
			remove := []string{"apt-get", "remove", "-y", "dash0-ruby-autoinstrumentation"}
			if target.Format == "rpm" {
				remove = []string{"dnf", "remove", "-y", "dash0-ruby-autoinstrumentation"}
			}
			testutil.ExecSucceeds(t, ctx, container, remove...)

			after := installedPackages(t, ctx, container, target.Format)
			assert.NotContains(t, after, "dash0-ruby-autoinstrumentation")
			assert.Contains(t, after, "dash0-opentelemetry")
			assert.Contains(t, after, "dash0-injector")
		})
	})
}

// withoutWeakDeps covers a host that skips weak dependencies, one image per
// format.
var withoutWeakDeps = []harness.Target{
	{Format: "deb", BaseImage: "debian:12"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// TestDash0OpenTelemetryWithoutWeakDependencies checks that a host skipping
// weak dependencies gets the injector and no languages, which is what keeps
// every language a Recommends rather than a Depends, and that naming a
// language installs it.
func TestDash0OpenTelemetryWithoutWeakDependencies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	harness.Run(t, withoutWeakDeps, func(t *testing.T, target harness.Target) {
		container := startContainer(t, ctx, target, true)
		installed := installedPackages(t, ctx, container, target.Format)

		t.Run("brings in only the required packages", func(t *testing.T) {
			assertInstalledAtPins(t, installed, required)
			for name := range languages {
				assert.NotContains(t, installed, name)
			}
		})

		t.Run("a language named on the command line is installed", func(t *testing.T) {
			install := []string{"apt-get", "install", "-y", "--no-install-recommends", "dash0-java-autoinstrumentation"}
			if target.Format == "rpm" {
				install = []string{"dnf", "install", "-y", "--setopt=install_weak_deps=False", "dash0-java-autoinstrumentation"}
			}
			testutil.ExecSucceeds(t, ctx, container, install...)

			after := installedPackages(t, ctx, container, target.Format)
			assertInstalledAtPins(t, after, map[string]string{"dash0-java-autoinstrumentation": "java"})
		})
	})
}

func startContainer(t *testing.T, ctx context.Context, target harness.Target, skipWeakDeps bool) testcontainers.Container {
	t.Helper()

	arch := testutil.TargetArch()
	skip := strconv.FormatBool(skipWeakDeps)
	return testutil.StartContainer(t, ctx, dir+"/Dockerfile."+target.Format, map[string]*string{
		"BASE_IMAGE":     &target.BaseImage,
		"ARCH":           &arch,
		"SKIP_WEAK_DEPS": &skip,
	})
}

// assertInstalledAtPins checks that each package in want is installed at the
// version its component's pins give.
func assertInstalledAtPins(t *testing.T, installed, want map[string]string) {
	t.Helper()

	for name, component := range want {
		version, ok := installed[name]
		if !assert.True(t, ok, "%s is not installed", name) {
			continue
		}
		assert.Equal(t, harness.PackageVersion(t, component), version, "%s version", name)
	}
}

// installedPackages returns the name and full version of every installed
// package.
func installedPackages(t *testing.T, ctx context.Context, container testcontainers.Container, format string) map[string]string {
	t.Helper()

	var output string
	installed := map[string]string{}
	switch format {
	case "deb":
		output = testutil.ExecSucceeds(t, ctx, container,
			"dpkg-query", "-W", "-f", "${db:Status-Abbrev} ${Package} ${Version}\n")
		for line := range strings.SplitSeq(output, "\n") {
			fields := strings.Fields(line)
			// dpkg-query lists removed-but-not-purged packages too; "ii" is
			// installed.
			if len(fields) == 3 && fields[0] == "ii" {
				installed[fields[1]] = fields[2]
			}
		}
	case "rpm":
		output = testutil.ExecSucceeds(t, ctx, container,
			"rpm", "-qa", "--qf", "%{NAME} %{VERSION}-%{RELEASE}\n")
		for line := range strings.SplitSeq(output, "\n") {
			if fields := strings.Fields(line); len(fields) == 2 {
				installed[fields[0]] = fields[1]
			}
		}
	default:
		t.Fatalf("unknown package format %q", format)
	}
	require.NotEmpty(t, installed, "no installed packages in:\n%s", output)
	return installed
}
