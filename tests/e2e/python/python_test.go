// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

// Package python_test exercises dash0-python-autoinstrumentation end to end:
// the package is installed from a local repository into a real base image, the
// injector puts the bundled tree on PYTHONPATH, and an application that
// imports nothing from OpenTelemetry is driven over the network. Everything
// asserted here is observed at an OTLP sink, so the test cannot pass unless
// the whole path works.
package python_test

import (
	"context"
	"testing"

	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/dash0hq/dash0-packages/tests/e2e/harness"
)

const (
	component   = "python"
	packageName = "dash0-python-autoinstrumentation"
	serviceName = "python-testapp"
	dir         = "tests/e2e/python"

	configFile = "/etc/opentelemetry/python/otel-config.yaml"
	distroName = "dash0-python"

	unreachableLogsEndpoint = "http://127.0.0.1:1/v1/logs"

	sqliteScope = "opentelemetry.instrumentation.sqlite3"
)

// matrix pairs each package format with a base image that uses it. The
// assertions do not vary by row: a package that behaves differently under dnf
// than under apt is the bug this is looking for.
var matrix = []harness.Target{
	{Format: "deb", BaseImage: "debian:12"},
	{Format: "rpm", BaseImage: "fedora:41"},
}

// Logs and metrics prove the package works: neither can reach the sink unless
// the injector loaded the bundled tree into a process that imports no
// OpenTelemetry package of its own, the startup checks passed, and the
// distribution configured an exporter pointed at the bridged endpoint. The
// sqlite3 CLIENT span proves the instrumentations loaded, and the Flask SERVER
// span is what the propagation cases are asserted against.
func TestPythonAutoInstrumentation(t *testing.T) {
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

		// The application logs through the standard library only. The record
		// can only reach the sink because the distribution attached an OTLP
		// handler to the root logger at interpreter startup.
		logs := workload.Sink.WaitForLogs(t, harness.ExportTimeout, func(l *otelsink.Logs) bool {
			return l.WithBodyContaining("handled request").Len() > 0
		})
		assert.NotEmpty(t, logs.WithBodyContaining("handled request").Records(),
			"the application's log records did not reach the sink")

		metrics := workload.Sink.WaitForMetrics(t, harness.ExportTimeout, otelsink.NonEmpty)
		assert.NotEmpty(t, metrics.Names(), "no metrics reached the sink")

		workload.AssertServiceName(t, serviceName)
		assertSQLiteClientSpan(t, workload)

		// Telemetry arrived at all only because this package's sitecustomize
		// wrapper copied OTEL_EXPORTER_OTLP_ENDPOINT into the DASH0_ variable
		// the distribution reads, so reaching this line is the proof that the
		// bridge works.
		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

func TestPythonDeclarativeConfiguration(t *testing.T) {
	ctx := context.Background()

	harness.Run(t, matrix, func(t *testing.T, target harness.Target) {
		workload := harness.Start(t, ctx, harness.Options{
			Target:      target,
			Component:   component,
			PackageName: packageName,
			ServiceName: serviceName,
			Dir:         dir,
			Env: map[string]string{
				"OTEL_CONFIG_FILE":                 configFile,
				"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT": unreachableLogsEndpoint,
			},
		})

		workload.Drive(t, ctx, 3)

		logs := workload.Sink.WaitForLogs(t, harness.ExportTimeout, func(l *otelsink.Logs) bool {
			return l.WithBodyContaining("handled request").Len() > 0
		})
		assert.NotEmpty(t, logs.WithBodyContaining("handled request").Records(),
			"no log records reached the sink: the configuration file was not loaded, "+
				"so OTEL_EXPORTER_OTLP_LOGS_ENDPOINT sent them to "+unreachableLogsEndpoint)

		metrics := workload.Sink.WaitForMetrics(t, harness.ExportTimeout, otelsink.NonEmpty)
		assert.NotEmpty(t, metrics.Names(),
			"no metrics reached the sink: the file's interval interpolation did not take effect")

		workload.AssertResourceAttribute(t, "telemetry.distro.name", distroName)
		workload.AssertServiceName(t, serviceName)
		assertSQLiteClientSpan(t, workload)
		workload.AssertPackageAttributes(t, component, packageName)
		workload.AssertPropagation(t, ctx, harness.PropagationCases())
	})
}

// assertSQLiteClientSpan checks for the CLIENT span the handler's sqlite3 calls
// produce. It exists only because the distribution patched sqlite3 in a
// process that imports no OpenTelemetry package itself.
func assertSQLiteClientSpan(t *testing.T, workload *harness.Workload) {
	t.Helper()

	traces := workload.Sink.WaitForTraces(t, harness.ExportTimeout, func(tr *otelsink.Traces) bool {
		return sqliteSpans(tr) > 0
	})
	assert.Positive(t, sqliteSpans(traces), "no CLIENT span from %s: sqlite3 was not instrumented", sqliteScope)
}

func sqliteSpans(tr *otelsink.Traces) int {
	n := 0
	for _, sv := range tr.WithKind(tracepb.Span_SPAN_KIND_CLIENT).Spans() {
		if sv.Scope.GetName() == sqliteScope {
			n++
		}
	}
	return n
}
