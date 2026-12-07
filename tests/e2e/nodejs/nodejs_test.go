// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package nodejs_test exercises dash0-nodejs-autoinstrumentation end to end:
// the package is installed from a local repository into a real base image, the
// injector activates it, and an uninstrumented HTTP server is driven over the
// network. Everything asserted here is observed at an OTLP sink, so the test
// cannot pass unless the whole path works.
package nodejs_test

import (
	"context"
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const (
	component   = "nodejs"
	packageName = "dash0-nodejs-autoinstrumentation"
	serviceName = "nodejs-testapp"
	dir         = "tests/e2e/nodejs"
)

// matrix pairs each package format with a base image that uses it. The
// assertions do not vary by row: a package that behaves differently on dnf
// than on apt is the bug this is looking for.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "node:24-bookworm"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// unreachableCollectorBaseURL is where telemetry would go if the distribution
// were configured from environment variables, since an explicit
// DASH0_OTEL_COLLECTOR_BASE_URL wins over register.js's bridge. With a
// configuration file in effect it only defaults OTEL_EXPORTER_OTLP_ENDPOINT,
// which the sink sets, so telemetry reaches the sink only from the file.
const unreachableCollectorBaseURL = "http://127.0.0.1:1"

// TestNodejsAutoInstrumentation installs the package as a host admin would,
// without setting OTEL_CONFIG_FILE, and checks the distribution is configured
// from the shipped /etc/opentelemetry/nodejs/otel-config.yaml. The file takes
// its endpoint and resource attributes from the environment by substitution.
// The telemetry.distro.* attributes prove the distribution's own resource
// detectors can be named in it.
func TestNodejsAutoInstrumentation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			Env:         map[string]string{"DASH0_OTEL_COLLECTOR_BASE_URL": unreachableCollectorBaseURL},
		})

		workload.Drive(t, ctx, 3)

		traces := workload.AssertInstrumented(t, serviceName)
		assertServerSpan(t, traces)

		assert.Positive(t, traces.WithResourceAttribute("telemetry.distro.name", "dash0-nodejs").Len(),
			"no spans carry telemetry.distro.name=dash0-nodejs: the dash0_distribution detector did not run")

		// These arrive via the file's attributes_list interpolation of
		// OTEL_RESOURCE_ATTRIBUTES, which register.js extends.
		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// TestNodejsEnvironmentConfiguration deletes the shipped configuration file,
// so the distribution configures itself from the environment. The endpoint
// then reaches the distribution only because this package's register.js
// copies OTEL_EXPORTER_OTLP_ENDPOINT into the DASH0_ variable the distribution
// reads, so telemetry arriving at all proves the bridge works.
func TestNodejsEnvironmentConfiguration(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			BuildArgs:   map[string]string{"REMOVE_CONFIG_FILE": "true"},
		})

		workload.Drive(t, ctx, 3)

		traces := workload.AssertInstrumented(t, serviceName)
		assertServerSpan(t, traces)

		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// assertServerSpan checks for a SERVER span from the HTTP instrumentation. It
// exists only because the injector loaded the agent into a process that does
// not require it itself, so this is the assertion that the package works at
// all.
func assertServerSpan(t *testing.T, traces *otelsink.Traces) {
	t.Helper()

	serverSpans := traces.WithKind(tracepb.Span_SPAN_KIND_SERVER).Spans()
	if assert.NotEmpty(t, serverSpans, "no SERVER span: the agent was not loaded") {
		assert.Contains(t, serverSpans[0].Scope.GetName(), "http",
			"expected the HTTP instrumentation scope on the server span")
	}
}
