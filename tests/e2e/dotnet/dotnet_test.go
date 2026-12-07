// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package dotnet_test exercises dash0-dotnet-autoinstrumentation end to end:
// the package is installed from a local repository into a real base image, the
// injector attaches the CoreCLR profiler, and an uninstrumented ASP.NET Core
// application is driven over the network. Everything asserted here is observed
// at an OTLP sink, so the test cannot pass unless the whole path works.
//
// The workload targets net6.0 deliberately. The injector skips any process
// whose target framework is older than its configured minimum major version,
// and its default is 8, so every assertion below also depends on the package's
// conf.d drop-in lowering that minimum to 6.
package dotnet_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-packaging/testutil"
	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/dash0hq/dash0-packages/internal/fetch"
	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const (
	component   = "dotnet"
	packageName = "dash0-dotnet-autoinstrumentation"
	serviceName = "dotnet-testapp"
	// entryAssemblyName is the service.name .NET falls back to without one
	// configured: the name of /app/testapp.dll.
	entryAssemblyName = "testapp"
	// entryAssemblyVersion is the service.version dash0_service_name reports
	// along with entryAssemblyName: testapp.csproj sets no version, so the SDK
	// default applies.
	entryAssemblyVersion = "1.0.0"
	dir                  = "tests/e2e/dotnet"

	// disabledLogLine is what the native profiler writes to its log when it
	// honours DASH0_DISABLE.
	disabledLogLine = "Profiler disabled: DASH0_DISABLE is true."
	// profilerLogDir is where the profiler logs when
	// OTEL_DOTNET_AUTO_LOG_DIRECTORY is not set.
	profilerLogDir = "/var/log/opentelemetry/dotnet"
)

// exportWindow is how long an absence assertion waits before deciding nothing
// arrived.
const exportWindow = 15 * time.Second

// metricsWindow bounds the wait for the first metrics export under the shipped
// configuration file: well above the 1s interval the Dockerfile sets, and well
// below the file's 60s default.
const metricsWindow = 20 * time.Second

// matrix pairs each package format with a base image that uses it. The
// assertions do not vary by row: a package that behaves differently on dnf
// than on apt is the bug this is looking for.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "mcr.microsoft.com/dotnet/aspnet:9.0-bookworm-slim"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// TestDotnetAutoInstrumentation runs the workload as installed. The
// distribution then reads the shipped otel-config.yaml, with no OTEL_CONFIG_FILE
// set. The workload still targets net6.0, so this also shows the minimum .NET
// version holds under the file: it is the injector's decision, made before the
// SDK reads any file.
func TestDotnetAutoInstrumentation(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
		})

		workload.Drive(t, ctx, 3)

		// The file sets no service.name. Under a file the SDK ignores
		// OTEL_SERVICE_NAME, which the Dockerfile sets in default_env.conf;
		// the dash0_service_name detector the file lists reads it instead.
		// Without that detector the process would report its entry assembly
		// name.
		//
		// The file lists no instrumentations, so the SERVER and CLIENT spans
		// show the distribution's default of enabling all of them; upstream
		// .NET would enable none.
		workload.AssertInstrumented(t, serviceName)
		traces := settledTraces(t, workload)
		assert.NotEmpty(t, traces.WithKind(tracepb.Span_SPAN_KIND_SERVER).Spans(),
			"no SERVER span: the profiler was not attached. If the package's "+
				"conf.d drop-in no longer sets "+
				"dotnet_auto_instrumentation_minimum_dotnet_major_version=6, the "+
				"injector skipped this net6.0 workload by design")
		assert.NotEmpty(t, traces.WithSpanAttributeValue("http.request.method", "GET").Spans(),
			"expected an HTTP GET server span")
		assert.NotEmpty(t, traces.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Spans(),
			"no CLIENT span: HttpClient was not instrumented")

		assertPropagated(t, workload)

		// Tie the telemetry back to the release this package pinned. Nothing
		// else in the suite would notice a package that installed one
		// distribution version and loaded another.
		assertDistro(t, ctx, workload)

		// The file passes OTEL_RESOURCE_ATTRIBUTES through attributes_list,
		// but the dash0.package.* attributes do not depend on that: the agent
		// reads them from the tree whatever the configuration.
		workload.AssertPackageAttributes(t, component, packageName)

		// With a file, .NET runs only the resource detectors it lists. One
		// attribute per detector the shipped file lists, other than
		// azureappservice, which reports nothing outside Azure.
		assertResourceKeys(t, workload, "container.id", "host.name", "os.type",
			"process.pid", "process.runtime.name")

		// Logs and metrics are decided per signal, like traces: with none
		// listed, the ILogger bridge and every meter are enabled. Under
		// upstream's rule a file listing only trace instrumentations exports
		// neither.
		logs := workload.Sink.WaitForLogs(t, harness.ExportTimeout, otelsink.NonEmpty)
		assert.NotEmpty(t, logs.Records(), "no log records: the ILogger bridge is not enabled")

		// The Dockerfile sets OTEL_METRIC_EXPORT_INTERVAL=1000 in
		// default_env.conf. Metrics within metricsWindow show that the file
		// interpolates it; without that, the reader falls back to the file's
		// own 60s default and the first export misses the window.
		metrics := workload.Sink.WaitForMetrics(t, metricsWindow, otelsink.NonEmpty)
		assert.NotEmpty(t, metrics.WithName("http.server.request.duration").Metrics(),
			"no http.server.request.duration: ASP.NET Core metrics are not enabled")
		assert.NotEmpty(t, metrics.WithName("dotnet.gc.collections").Metrics(),
			"no dotnet.gc.collections: runtime metrics are not enabled")

		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// TestDotnetEnvironmentConfiguration deletes the shipped configuration file, so
// the distribution configures itself from the OTEL_ environment variables.
// OTEL_SERVICE_NAME, set in default_env.conf, applies again.
func TestDotnetEnvironmentConfiguration(t *testing.T) {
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

		workload.AssertInstrumented(t, serviceName)
		traces := settledTraces(t, workload)
		assert.NotEmpty(t, traces.WithKind(tracepb.Span_SPAN_KIND_SERVER).Spans(),
			"no SERVER span: ASP.NET Core was not instrumented")
		assert.NotEmpty(t, traces.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Spans(),
			"no CLIENT span: HttpClient was not instrumented")
		assertPropagated(t, workload)

		workload.AssertPackageAttributes(t, component, packageName)

		// Runtime metrics come from the instrumentation rather than from the
		// application, so they are the second, independent proof that the
		// profiler is live and exporting.
		metrics := workload.Sink.WaitForMetrics(t, harness.ExportTimeout, otelsink.NonEmpty)
		assert.NotEmpty(t, metrics.Names(), "expected the distribution's runtime metrics")

		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// TestDotnetConfigFileServiceName sets service.name in OTEL_RESOURCE_ATTRIBUTES
// as well as OTEL_SERVICE_NAME, with the shipped otel-config.yaml in effect.
// The file passes the first through attributes_list, and dash0_service_name
// applies OTEL_SERVICE_NAME only when there is no service.name, so
// OTEL_RESOURCE_ATTRIBUTES wins. Without a file the SDK's order is the
// reverse, so seeing that name also proves the file is in effect.
func TestDotnetConfigFileServiceName(t *testing.T) {
	ctx := context.Background()
	const configuredName = "dotnet-configured"

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:             target,
			Component:          component,
			PackageName:        packageName,
			ServiceName:        serviceName,
			Dir:                dir,
			ResourceAttributes: "service.name=" + configuredName,
		})

		workload.Drive(t, ctx, 3)

		workload.AssertInstrumented(t, configuredName)
		workload.AssertPackageAttributes(t, component, packageName)
	})
}

// TestDotnetAutomaticServiceName leaves OTEL_SERVICE_NAME out of
// default_env.conf, with the shipped otel-config.yaml in effect. The
// dash0_service_name detector then reports the entry assembly name, and its
// informational version as service.version.
func TestDotnetAutomaticServiceName(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			BuildArgs:   map[string]string{"SET_SERVICE_NAME": "false"},
		})

		workload.Drive(t, ctx, 3)

		workload.AssertInstrumented(t, entryAssemblyName)
		workload.AssertResourceAttribute(t, "service.version", entryAssemblyVersion)
	})
}

// TestDotnetAutomaticServiceNameDisabled is TestDotnetAutomaticServiceName with
// DASH0_AUTOMATIC_SERVICE_NAME=false. The detector then adds nothing, and
// .NET's own fallback still reports the entry assembly name, but no
// service.version.
//
// The variable is set on the container, not in default_env.conf, so this
// checks the agent's own handling and not the injector forwarding DASH0_
// names; the Java suite covers the forwarding.
func TestDotnetAutomaticServiceNameDisabled(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			BuildArgs:   map[string]string{"SET_SERVICE_NAME": "false"},
			Env:         map[string]string{"DASH0_AUTOMATIC_SERVICE_NAME": "false"},
		})

		workload.Drive(t, ctx, 3)

		workload.AssertInstrumented(t, entryAssemblyName)
		for _, resource := range workload.Resources(t) {
			for _, attribute := range resource.GetAttributes() {
				assert.NotEqual(t, "service.version", attribute.GetKey(),
					"service.version=%v reported although DASH0_AUTOMATIC_SERVICE_NAME=false",
					attribute.GetValue())
			}
		}
	})
}

// TestDotnetCollectorBaseURL sets DASH0_OTEL_COLLECTOR_BASE_URL and leaves
// OTEL_EXPORTER_OTLP_ENDPOINT unset, with the shipped otel-config.yaml in
// effect. The distribution copies the base URL into
// OTEL_EXPORTER_OTLP_ENDPOINT before the file is read; without that, the file
// sends to http://localhost:4318 and nothing reaches the sink.
//
// The variable is set on the container, not in default_env.conf, so this
// checks the agent's own handling and not the injector forwarding DASH0_
// names; the Java suite covers the forwarding.
func TestDotnetCollectorBaseURL(t *testing.T) {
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

		workload.AssertInstrumented(t, serviceName)
	})
}

// TestDotnetDisable checks that DASH0_DISABLE=true keeps the agent from
// instrumenting anything although the injector still attaches it.
//
// The variable is set on the container, not in default_env.conf, so this
// checks the agent's own handling and not the injector forwarding DASH0_
// names; the Java suite covers the forwarding.
func TestDotnetDisable(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix[:1], func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			Env:         map[string]string{"DASH0_DISABLE": "true"},
		})

		workload.Drive(t, ctx, 3)

		// Silence at the sink alone also follows from a profiler that was
		// never attached, so first require the profiler to say it stood down.
		code, output := testutil.ExecInContainer(t, ctx, workload.Container,
			"sh", "-c", "cat "+profilerLogDir+"/*")
		require.Equal(t, 0, code, "cannot read the profiler logs in %s: %s", profilerLogDir, output)
		require.Contains(t, output, disabledLogLine,
			"the profiler never logged %q: it was not attached, or it did not see DASH0_DISABLE",
			disabledLogLine)

		time.Sleep(exportWindow)

		require.Empty(t, workload.Resources(t),
			"telemetry arrived %s after the workload was driven with DASH0_DISABLE=true",
			exportWindow)
	})
}

// assertPropagated checks that the outbound call carried the trace context: the
// SERVER span for /downstream must be a child of the CLIENT span that called
// it. Both are exported by the same process, so this needs only one service.
//
// It does not prove the configuration file's propagator section works. The
// .NET runtime injects and extracts W3C traceparent for HttpClient and ASP.NET
// Core itself, so HTTP keeps its context even with no OpenTelemetry propagator;
// the section matters for instrumentations that use OpenTelemetry's
// propagation API, such as the messaging ones.
func assertPropagated(t *testing.T, workload *harness.Workload) {
	t.Helper()

	propagated := func(tr *otelsink.Traces) bool {
		clients := map[string]bool{}
		for _, client := range tr.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Spans() {
			clients[string(client.Span.GetTraceId())+string(client.Span.GetSpanId())] = true
		}
		for _, server := range tr.WithKind(tracepb.Span_SPAN_KIND_SERVER).Spans() {
			if clients[string(server.Span.GetTraceId())+string(server.Span.GetParentSpanId())] {
				return true
			}
		}
		return false
	}

	// WaitForTraces fails the test itself if the condition never holds.
	workload.Sink.WaitForTraces(t, harness.ExportTimeout, propagated)
}

// settledTraces waits until both a SERVER and a CLIENT span have arrived, and
// returns the traces seen by then, or by harness.ExportTimeout.
//
// The first export alone is not enough: it can come from a request the agent
// traced only in part, such as one served while the instrumentation was still
// starting. Returning on timeout instead of failing leaves the assertions that
// follow to say which kind is missing.
func settledTraces(t *testing.T, workload *harness.Workload) *otelsink.Traces {
	t.Helper()

	deadline := time.Now().Add(harness.ExportTimeout)
	for {
		traces := workload.Sink.Traces(t)
		settled := traces.WithKind(tracepb.Span_SPAN_KIND_SERVER).Len() > 0 &&
			traces.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Len() > 0
		if settled || time.Now().After(deadline) {
			return traces
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// assertDistro ties the telemetry back to the pinned distribution release.
//
// The chain runs pin -> VERSION in the installed payload -> what the running
// agent reports, so a package built from a release other than the pinned one
// breaks it at the first link. The tree's VERSION file holds the upstream
// instrumentation version, then <release tag>@<upstream commit>; the agent
// reports the release tag, without its "v", as telemetry.distro.version.
func assertDistro(t *testing.T, ctx context.Context, workload *harness.Workload) {
	t.Helper()

	code, output := testutil.ExecInContainer(t, ctx, workload.Container,
		"cat", "/usr/lib/opentelemetry/dotnet/glibc/VERSION")
	require.Equal(t, 0, code, "cannot read the installed VERSION file: %s", output)

	lines := versionLines(output)
	require.Len(t, lines, 2,
		"expected VERSION to hold the upstream version and the release tag, got %q", output)

	// The first link: the payload is the release release.txt fetches, which for
	// a rollback pin is the release after +really.
	wantTag, err := fetch.ContentVersion(harness.PinnedRelease(t, component))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(lines[1], wantTag+"@"),
		"the installed tree reports release %q, but release.txt fetches %q", lines[1], wantTag)

	// The second link: the agent that actually ran came from that release.
	resources := workload.Resources(t)
	require.NotEmpty(t, resources, "no telemetry reached the sink at all")

	seen := map[string][]string{}
	for _, resource := range resources {
		for _, attribute := range resource.GetAttributes() {
			switch key := attribute.GetKey(); key {
			case "telemetry.distro.name", "telemetry.distro.version":
				seen[key] = append(seen[key], attribute.GetValue().GetStringValue())
			}
		}
	}

	assert.Contains(t, seen["telemetry.distro.name"], "dash0-dotnet",
		"telemetry does not identify the Dash0 .NET distribution; names seen: %v",
		seen["telemetry.distro.name"])
	wantVersion := strings.TrimPrefix(wantTag, "v")
	assert.Contains(t, seen["telemetry.distro.version"], wantVersion,
		"the running agent does not report the pinned release %s; versions seen: %v",
		wantVersion, seen["telemetry.distro.version"])
}

// versionLines pulls the VERSION file's content out of a container exec's
// combined output.
//
// The injector is preloaded into every process in these images, `cat`
// included, and these suites run it at debug level, so its diagnostics are
// interleaved on the same stream as the file. Dropping its lines is what
// leaves the file.
func versionLines(output string) []string {
	var lines []string
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[otel-injector]") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// assertResourceKeys requires every key to appear on some resource the sink
// received.
func assertResourceKeys(t *testing.T, workload *harness.Workload, keys ...string) {
	t.Helper()

	seen := map[string]bool{}
	for _, resource := range workload.Resources(t) {
		for _, attribute := range resource.GetAttributes() {
			seen[attribute.GetKey()] = true
		}
	}
	for _, key := range keys {
		assert.True(t, seen[key], "no %s resource attribute: its detector did not run", key)
	}
}
