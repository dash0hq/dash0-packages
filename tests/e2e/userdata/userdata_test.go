// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package userdata_test installs the Dash0 packages the way an EC2 user data
// script does: a script file run as root at first boot by bash with no
// interpreter flags, no TTY, no stdin and nothing exported around it.
package userdata_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-packaging/testutil"
	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const (
	dir = "tests/e2e/userdata"

	// userDataPath is where both Dockerfiles put the script under test.
	userDataPath = "/dash0-user-data.sh"

	// installSeconds bounds one run of the install script.
	installSeconds = 300

	// timeoutExitCode is the status coreutils timeout exits with after killing
	// a child that outlived its bound.
	timeoutExitCode = 124

	// terminalMarker is what the run prints when any of its three standard
	// descriptors is a terminal.
	terminalMarker = "DASH0-USERDATA-TTY"

	appPath    = "/app/app.py"
	appLogPath = "/var/log/dash0-userdata-app.log"
	appPort    = "3000/tcp"

	// preloadPath is the file the dash0-injector package writes and the
	// dynamic loader reads at every exec.
	preloadPath = "/etc/ld.so.preload"

	injectorPackage = "dash0-injector"

	// productionHost is the host the dash0-keyring package's own repository
	// definition names.
	productionHost = "packages.dash0.com"

	// localRepositoryURI is how apt spells the suite's repository in the
	// transcript of apt-get update.
	localRepositoryURI = "file:/local-repo"

	component   = "python"
	packageName = "dash0-python-autoinstrumentation"
	serviceName = "python-testapp"
)

// matrix is one base image per package format.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "debian:12"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// aptPrerequisites is the package list the published apt instructions install
// before anything else, reproduced in user-data-apt.sh.
var aptPrerequisites = []string{"curl", "gnupg", "ca-certificates"}

// dash0Packages is every package the documented install command brings in.
var dash0Packages = []string{
	"dash0-opentelemetry",
	injectorPackage,
	"dash0-keyring",
	"dash0-dotnet-autoinstrumentation",
	"dash0-java-autoinstrumentation",
	"dash0-nodejs-autoinstrumentation",
	"dash0-python-autoinstrumentation",
	"dash0-ruby-autoinstrumentation",
}

// repositoryDefinition is the file the install script writes by hand, per
// package format.
var repositoryDefinition = map[string]string{
	"deb": "/etc/apt/sources.list.d/dash0.sources",
	"rpm": "/etc/yum.repos.d/dash0.repo",
}

// userDataScripts names the install script each image carries, relative to
// the suite directory.
var userDataScripts = []string{"user-data-apt.sh", "user-data-rpm.sh"}

// errorHandlingFlags are the bash settings cloud-init does not add to the
// user data it was handed.
var errorHandlingFlags = []string{"set -e", "set -u", "set -o pipefail"}

// TestUserDataScriptsRunTheWayCloudInitRunsThem checks the two properties of
// the scripts themselves that no container shows.
func TestUserDataScriptsRunTheWayCloudInitRunsThem(t *testing.T) {
	for _, name := range userDataScripts {
		t.Run(name, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join(testutil.RepoRoot(t), dir, name))
			require.NoError(t, err)
			script := string(content)

			assert.True(t, strings.HasPrefix(script, "#!/bin/bash\n"),
				"cloud-init decides what to do with user data from its first line, and %s does not open with a bare bash shebang",
				name)
			for _, flag := range errorHandlingFlags {
				assert.NotContains(t, script, flag,
					"%s carries %q, which a pasted snippet does not, and the suite would stop testing the unattended install",
					name, flag)
			}
		})
	}
}

// TestUserDataScriptInstallsUnattended runs the install script the way
// cloud-init runs user data and checks what a pasted snippet gets no second
// chance at.
func TestUserDataScriptInstallsUnattended(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		container := testutil.StartContainer(t, ctx, dockerfile(target), buildArgs(target))

		switch target.Format {
		case "deb":
			t.Run("the base image carries none of the prerequisites the script installs", func(t *testing.T) {
				preinstalled := installedPackages(t, ctx, container, target.Format)
				for _, name := range aptPrerequisites {
					assert.NotContains(t, preinstalled, name,
						"%s already carries %s, so the script installing it proves nothing",
						target.BaseImage, name)
				}
			})

			t.Run("nothing exports DEBIAN_FRONTEND around the script", func(t *testing.T) {
				code, output := testutil.ExecInContainer(t, ctx, container, "printenv", "DEBIAN_FRONTEND")
				assert.NotEqual(t, 0, code,
					"DEBIAN_FRONTEND is exported as %q, so this suite is testing an attended install",
					strings.TrimSpace(output))
			})

		case "rpm":
			t.Run("the base image carries the curl the documented instructions use", func(t *testing.T) {
				code, output := testutil.ExecInContainer(t, ctx, container, "sh", "-c", "command -v curl")
				assert.Equal(t, 0, code,
					"%s carries no curl, and the documented dnf instructions install no prerequisite before fetching the certificate with it:\n%s",
					target.BaseImage, output)
			})
		}

		blockProductionRepository(t, ctx, container, target)

		t.Run("the image carries no Dash0 package before the script runs", func(t *testing.T) {
			preinstalled := installedPackages(t, ctx, container, target.Format)
			for _, name := range dash0Packages {
				assert.NotContains(t, preinstalled, name,
					"%s is installed before the script runs, so the image installed it at build time and the suite is testing a build-time install",
					name)
			}
			assert.False(t, testutil.FileExistsInContainer(t, ctx, container, preloadPath),
				"%s exists before the script runs, so the injector was already in place", preloadPath)
		})

		firstRun := runUserData(t, ctx, container, target)
		firstInstalled := installedPackages(t, ctx, container, target.Format)

		t.Run("the first run installs every Dash0 package whatever it exits with", func(t *testing.T) {
			for _, name := range dash0Packages {
				assert.Contains(t, firstInstalled, name,
					"%s is not installed after the first run, which exited %d:\n%s",
					name, firstRun.code, firstRun.output)
			}
		})

		if target.Format == "deb" {
			t.Run("the documented prerequisite step completes with no TTY", func(t *testing.T) {
				for _, name := range aptPrerequisites {
					assert.Contains(t, firstInstalled, name,
						"%s is not installed after the first run, so the prerequisite step did not complete:\n%s",
						name, firstRun.output)
				}
			})
		}

		t.Run("dash0-keyring takes over the repository definition the script wrote", func(t *testing.T) {
			path := repositoryDefinition[target.Format]
			owner := []string{"dpkg-query", "-S", path}
			if target.Format == "rpm" {
				owner = []string{"rpm", "-qf", path}
			}
			output := testutil.ExecSucceeds(t, ctx, container, owner...)
			assert.Contains(t, output, "dash0-keyring",
				"%s is owned by no package, so the host never gets the definition maintained for it", path)
		})

		secondRun := runUserData(t, ctx, container, target)
		secondInstalled := installedPackages(t, ctx, container, target.Format)

		t.Run("running the script a second time exits cleanly and changes nothing", func(t *testing.T) {
			assert.Equal(t, 0, secondRun.code,
				"the second run exited %d:\n%s", secondRun.code, secondRun.output)
			assert.Equal(t, firstInstalled, secondInstalled,
				"the second run changed the installed packages")
		})
	})
}

// TestUserDataInstallInstrumentsAProcessStartedAfterIt installs into a
// container that is already running and starts the application after the
// install, which is the order a host sees.
func TestUserDataInstallInstrumentsAProcessStartedAfterIt(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		sink := otelsink.Start(t)
		env := sink.Env()
		env["OTEL_SERVICE_NAME"] = serviceName
		env["OTEL_TRACES_EXPORTER"] = "otlp"
		env["OTEL_METRICS_EXPORTER"] = "otlp"
		env["OTEL_LOGS_EXPORTER"] = "otlp"
		env["OTEL_BSP_SCHEDULE_DELAY"] = "1000"
		env["OTEL_METRIC_EXPORT_INTERVAL"] = "1000"
		env["OTEL_METRIC_EXPORT_TIMEOUT"] = "900"
		env["OTEL_INJECTOR_LOG_LEVEL"] = "debug"

		image := testutil.ImageOf(t, testutil.StartContainer(t, ctx, dockerfile(target), buildArgs(target)))
		container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Image:           image,
				ImagePlatform:   "linux/" + testutil.TargetArch(),
				ExposedPorts:    []string{appPort},
				Env:             env,
				HostAccessPorts: sink.HostAccessPorts(),
				WaitingFor:      wait.ForLog("").WithStartupTimeout(2 * time.Minute),
			},
			Started: true,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = container.Terminate(context.Background()) })
		t.Cleanup(func() {
			if !t.Failed() {
				return
			}
			_, log := testutil.ExecInContainer(t, ctx, container, "cat", appLogPath)
			t.Logf("application output:\n%s", log)
		})

		blockProductionRepository(t, ctx, container, target)

		require.False(t, testutil.FileExistsInContainer(t, ctx, container, preloadPath),
			"%s exists before the install, so the image carries the injector and nothing here shows the install put it there",
			preloadPath)
		preinstalled := installedPackages(t, ctx, container, target.Format)
		for _, name := range dash0Packages {
			require.NotContains(t, preinstalled, name,
				"%s is installed before the install script runs, so the application would be instrumented whatever the script did",
				name)
		}

		run := runUserData(t, ctx, container, target)

		installed := installedPackages(t, ctx, container, target.Format)
		for _, name := range []string{injectorPackage, packageName} {
			require.Contains(t, installed, name,
				"%s is not installed after the install script, which exited %d:\n%s",
				name, run.code, run.output)
		}

		testutil.ExecInContainer(t, ctx, container, "bash", "-c",
			fmt.Sprintf("setsid python3 %s < /dev/null > %s 2>&1 &", appPath, appLogPath))

		require.NoError(t,
			wait.ForHTTP("/").WithPort(appPort).WithStartupTimeout(2*time.Minute).WaitUntilReady(ctx, container),
			"the application never served on %s after the install; its output is in %s", appPort, appLogPath)

		workload := &harness.Workload{Sink: sink, Container: container}
		workload.Drive(t, ctx, 3)

		workload.AssertInstrumented(t, serviceName)
		workload.AssertServiceName(t, serviceName)
		workload.AssertPackageAttributes(t, component, packageName)
	})
}

// userDataRun is the outcome of one run of the install script.
type userDataRun struct {
	code   int
	output string
}

// runUserData runs the install script the way cloud-init runs user data: bash
// with no interpreter flags, no TTY and no stdin, under a bound that turns a
// prompt waiting for an answer into a failure.
func runUserData(t *testing.T, ctx context.Context, container testcontainers.Container, target harness.Target) userDataRun {
	t.Helper()

	code, output := testutil.ExecInContainer(t, ctx, container, "bash", "-c",
		fmt.Sprintf("if [ -t 0 ] || [ -t 1 ] || [ -t 2 ]; then echo %s; fi; timeout %d bash %s < /dev/null",
			terminalMarker, installSeconds, userDataPath))
	require.NotEqual(t, timeoutExitCode, code,
		"%s did not finish within %ds, which is what an install waiting for an answer looks like:\n%s",
		userDataPath, installSeconds, output)
	require.NotContains(t, output, terminalMarker,
		"the run had a terminal on one of its standard descriptors, so apt and dpkg could pick an interactive frontend and the suite is testing an attended install")
	require.NotContains(t, output, productionHost,
		"the run reached %s, so it read the repository definition dash0-keyring installed and not the one the script wrote:\n%s",
		productionHost, output)
	if target.Format == "deb" {
		require.Contains(t, output, localRepositoryURI,
			"the run never read %s, so apt resolved the Dash0 packages from somewhere else:\n%s",
			localRepositoryURI, output)
	}
	return userDataRun{code: code, output: output}
}

// blockProductionRepository makes any read of packages.dash0.com from inside
// the container fail and say so.
func blockProductionRepository(t *testing.T, ctx context.Context, container testcontainers.Container, target harness.Target) {
	t.Helper()

	testutil.ExecSucceeds(t, ctx, container, "bash", "-c",
		fmt.Sprintf("echo '127.0.0.1 %s' >> /etc/hosts", productionHost))
	if target.Format == "rpm" {
		testutil.ExecSucceeds(t, ctx, container, "bash", "-c",
			"echo 'skip_if_unavailable=False' >> /etc/dnf/dnf.conf")
	}
}

func dockerfile(target harness.Target) string {
	return dir + "/Dockerfile." + target.Format
}

func buildArgs(target harness.Target) map[string]*string {
	arch := testutil.TargetArch()
	return map[string]*string{"BASE_IMAGE": &target.BaseImage, "ARCH": &arch}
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
