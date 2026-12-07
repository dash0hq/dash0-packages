// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package java_test exercises dash0-java-autoinstrumentation end to end: the
// package is installed from a local repository into a real base image, the
// injector appends -javaagent: to JAVA_TOOL_OPTIONS, and an application
// compiled without the OpenTelemetry API on its classpath is driven over the
// network. Everything asserted here is observed at an OTLP sink, so the test
// cannot pass unless the whole path works.
package java_test

import (
	"context"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-packaging/testutil"
	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const (
	component   = "java"
	packageName = "dash0-java-autoinstrumentation"
	serviceName = "java-testapp"
	dir         = "tests/e2e/java"

	httpServerScope = "io.opentelemetry.java-http-server"
	urlConnScope    = "io.opentelemetry.http-url-connection"

	// disabledLogLine is what the distribution logs at startup when it honours
	// DASH0_DISABLE.
	disabledLogLine = "DASH0_DISABLE is set to true"
)

// exportWindow is how long an absence assertion waits before deciding nothing
// arrived.
const exportWindow = 15 * time.Second

// unreachableTracesEndpoint is where spans would go if the distribution were
// configured from environment variables. The shipped configuration file does
// not read OTEL_EXPORTER_OTLP_TRACES_ENDPOINT, so spans reach the sink only
// when the file is in effect.
const unreachableTracesEndpoint = "http://127.0.0.1:1/v1/traces"

// matrix pairs each package format with a base image that uses it. The
// assertions do not vary by row: a package that behaves differently on dnf
// than on apt is the bug this is looking for.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "eclipse-temurin:21-jdk"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// TestJavaAutoInstrumentation installs the package as a host admin would,
// without setting OTEL_CONFIG_FILE, and checks the distribution is configured
// from the shipped /etc/opentelemetry/java/otel-config.yaml.
func TestJavaAutoInstrumentation(t *testing.T) {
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
		assertServerAndClientSpans(t, traces)

		assert.Positive(t, traces.WithResourceAttribute("telemetry.distro.name", "dash0-java").Len(),
			"no spans carry telemetry.distro.name=dash0-java: the jar in the package "+
				"is not the Dash0 distribution, or Dash0DeclarativeConfigurationCustomizerProvider "+
				"did not add the attribute, which is what supplies it under a configuration file")

		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// TestJavaCollectorBaseURL sets DASH0_OTEL_COLLECTOR_BASE_URL and leaves
// OTEL_EXPORTER_OTLP_ENDPOINT unset, with the shipped configuration file in
// effect. The file then resolves every endpoint to the specification default,
// and the distribution must replace it with the base URL.
func TestJavaCollectorBaseURL(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:           target,
			Component:        component,
			PackageName:      packageName,
			ServiceName:      serviceName,
			Dir:              dir,
			EndpointVariable: "DASH0_OTEL_COLLECTOR_BASE_URL",
		})

		workload.Drive(t, ctx, 3)

		traces := workload.AssertInstrumented(t, serviceName)
		assertServerAndClientSpans(t, traces)
	})
}

// TestJavaEnvironmentConfiguration deletes the shipped configuration file, so
// the distribution configures itself from the environment. It covers the path
// a host takes once it removes that file or names another one in
// OTEL_CONFIG_FILE.
func TestJavaEnvironmentConfiguration(t *testing.T) {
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
		assertServerAndClientSpans(t, traces)

		var keys []string
		for _, resource := range workload.Resources(t) {
			for _, attribute := range resource.GetAttributes() {
				keys = append(keys, attribute.GetKey())
			}
		}
		require.Contains(t, keys, "process.command_args",
			"no telemetry carries process.command_args: the declarative process "+
				"detector does not contribute it, so the shipped otel-config.yaml is "+
				"still in effect and REMOVE_CONFIG_FILE did not delete it")

		workload.AssertResourceAttribute(t, "telemetry.distro.name", "dash0-java")
		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// TestJavaDisable checks that DASH0_DISABLE=true stops the distribution from
// sending telemetry, with the variable reaching the JVM through
// default_env.conf and therefore through the injector's allowed prefix list.
// It runs on both configuration paths, which honour the variable in different
// classes and log the same line.
func TestJavaDisable(t *testing.T) {
	ctx := context.Background()

	paths := []struct {
		name      string
		buildArgs map[string]string
	}{
		{name: "declarative"},
		{name: "environment", buildArgs: map[string]string{"REMOVE_CONFIG_FILE": "true"}},
	}

	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
				workload := harness.Start(t, ctx, harness.Options{
					Target:      target,
					Component:   component,
					PackageName: packageName,
					ServiceName: serviceName,
					Dir:         dir,
					BuildArgs:   path.buildArgs,
					Env:         map[string]string{"E2E_INJECTOR_ENV": "DASH0_DISABLE=true"},
				})

				workload.Drive(t, ctx, 3)

				// Silence at the sink alone also follows from an agent that was never
				// attached, so first require the distribution to say it disabled itself.
				require.Contains(t, testutil.ContainerLogs(t, ctx, workload.Container), disabledLogLine,
					"the workload never logged %q: the agent was not attached, or the "+
						"distribution did not see DASH0_DISABLE", disabledLogLine)

				time.Sleep(exportWindow)

				require.Empty(t, workload.Resources(t),
					"telemetry arrived %s after the workload was driven, with "+
						"DASH0_DISABLE=true in default_env.conf: either the distribution "+
						"did not honour it, or the installed injector does not forward "+
						"DASH0_ names out of that file",
					exportWindow)
			})
		})
	}
}

func assertServerAndClientSpans(t *testing.T, traces *otelsink.Traces) {
	t.Helper()

	serverSpans := traces.WithKind(tracepb.Span_SPAN_KIND_SERVER).Spans()
	if assert.NotEmpty(t, serverSpans, "no SERVER span: com.sun.net.httpserver was not instrumented") {
		assert.Equal(t, httpServerScope, serverSpans[0].Scope.GetName(),
			"expected the com.sun.net.httpserver instrumentation scope on the server span")
	}

	clientSpans := traces.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Spans()
	if assert.NotEmpty(t, clientSpans, "no CLIENT span: HttpURLConnection was not instrumented") {
		assert.Equal(t, urlConnScope, clientSpans[0].Scope.GetName(),
			"expected the HttpURLConnection instrumentation scope on the client span")
	}
}
