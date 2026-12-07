// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package ruby_test exercises dash0-ruby-autoinstrumentation end to end: the
// package is installed from a local repository into a real base image, the
// injector adds the bundled entry file to RUBYOPT, and an application that
// requires nothing from OpenTelemetry is driven over the network. Everything
// asserted here is observed at an OTLP sink, so the test cannot pass unless
// the whole path works.
package ruby_test

import (
	"context"
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const (
	component   = "ruby"
	packageName = "dash0-ruby-autoinstrumentation"
	serviceName = "ruby-testapp"
	dir         = "tests/e2e/ruby"

	netHTTPScope = "OpenTelemetry::Instrumentation::Net::HTTP"
)

// matrix pairs each package format with a base image that uses it. The
// assertions do not vary by row: a package that behaves differently on dnf
// than on apt is the bug this is looking for.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "ruby:3.3-bookworm"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// unreachableTracesEndpoint is where spans would go if the distribution were
// configured from environment variables. The shipped configuration file does
// not read OTEL_EXPORTER_OTLP_TRACES_ENDPOINT, so spans reach the sink only
// when the file is in effect.
const unreachableTracesEndpoint = "http://127.0.0.1:1/v1/traces"

// TestRubyAutoInstrumentation installs the package as a host admin would,
// without setting OTEL_CONFIG_FILE, and checks the distribution is configured
// from the shipped /etc/opentelemetry/ruby/otel-config.yaml. The file takes its
// endpoint and resource attributes from the environment by substitution. The
// telemetry.distro.* attributes prove the distribution's own resource
// detectors can be named in it.
func TestRubyAutoInstrumentation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			Env:         map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": unreachableTracesEndpoint},
		})

		workload.Drive(t, ctx, 3)

		traces := workload.AssertInstrumented(t, serviceName)
		assertNetHTTPClientSpan(t, traces)

		assert.Positive(t, traces.WithResourceAttribute("telemetry.distro.name", "dash0-ruby").Len(),
			"no spans carry telemetry.distro.name=dash0-ruby: the dash0_distribution detector did not run")

		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// TestRubyEnvironmentConfiguration deletes the shipped configuration file, so
// the distribution configures itself from the environment. The endpoint then
// reaches the distribution only because this package's entry file copies
// OTEL_EXPORTER_OTLP_ENDPOINT into the DASH0_ variable the distribution reads,
// so telemetry arriving at all proves the bridge works.
func TestRubyEnvironmentConfiguration(t *testing.T) {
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
		assertNetHTTPClientSpan(t, traces)

		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// assertNetHTTPClientSpan checks for the span the test application's outbound
// request produces. It exists only because the injector loaded the agent into
// a process that does not require it itself, and the instrumentation patched
// net/http when the application loaded it.
func assertNetHTTPClientSpan(t *testing.T, traces *otelsink.Traces) {
	t.Helper()

	clientSpans := traces.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Spans()
	if !assert.NotEmpty(t, clientSpans, "no CLIENT span: net/http was not instrumented") {
		return
	}
	assert.Equal(t, netHTTPScope, clientSpans[0].Scope.GetName(),
		"expected the net/http instrumentation scope on the client span")
}
