// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package harness holds what every end-to-end language suite needs: the
// format/base-image matrix, container startup, and the assertions that are the
// same for every language because they come from the packaging rather than
// from the distribution inside it.
//
// The container plumbing is upstream's testutil, imported rather than copied.
// A vendor package that replaces an upstream package has to behave the same
// way under the same harness, so running under upstream's is the point.
package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dash0hq/dash0-packages/internal/fetch"
	"github.com/open-telemetry/opentelemetry-packaging/testutil"
	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
)

// ExportTimeout bounds how long to wait for a signal to reach the sink. The
// agents flush on ~1s schedules, set in the Dockerfiles, so this is generous.
const ExportTimeout = 90 * time.Second

// Target is one (package format, base image) combination.
type Target struct {
	// Format is "deb" or "rpm" and selects Dockerfile.<format>.
	Format string
	// BaseImage is the container image the packages are installed into.
	BaseImage string
}

// Slug makes a base image name usable as a subtest name.
func (t Target) Slug() string {
	return strings.NewReplacer(":", "-", "/", "-").Replace(t.BaseImage)
}

// Workload is a started container plus the sink its telemetry goes to.
type Workload struct {
	Sink      *otelsink.Sink
	Container testcontainers.Container
}

// Options configures one end-to-end case.
type Options struct {
	Target Target
	// Component is the packaging/common subdirectory, used to read the version
	// pins the package is expected to report.
	Component string
	// PackageName is the concrete Dash0 package under test.
	PackageName string
	// ServiceName must match OTEL_SERVICE_NAME in the Dockerfile.
	ServiceName string
	// Dir is the directory holding the Dockerfiles, relative to the repo root.
	Dir string
	// Env adds to or overrides the sink's environment.
	Env map[string]string
	// EndpointVariable names the variable that carries the sink's endpoint, in
	// place of OTEL_EXPORTER_OTLP_ENDPOINT, which is then left unset.
	EndpointVariable string
	// ResourceAttributes is appended to the sink's OTEL_RESOURCE_ATTRIBUTES,
	// in its wire format. Setting that variable through Env instead drops
	// the test.id attribute the sink matches telemetry by.
	ResourceAttributes string
	// BuildArgs adds to the image build arguments.
	BuildArgs map[string]string
}

// Start builds the image for a target, starts the workload, and waits for it
// to serve.
//
// The OTLP endpoint is passed as container environment rather than written
// into default_env.conf, which is how a real deployment configures a service
// and, for these packages, is also what exercises the bridge from
// OTEL_EXPORTER_OTLP_ENDPOINT to the DASH0_ variable the distributions
// actually read.
func Start(t *testing.T, ctx context.Context, opts Options) *Workload {
	t.Helper()

	arch := testutil.TargetArch()
	buildArgs := map[string]*string{
		"BASE_IMAGE": &opts.Target.BaseImage,
		"ARCH":       &arch,
	}
	for k, v := range opts.BuildArgs {
		buildArgs[k] = &v
	}

	sink := otelsink.Start(t)
	env := sink.Env()
	// The injector and the startup checks explain what they decided only at
	// debug level. Container output is printed only when a test fails, so this
	// costs nothing on success and is the difference between "no telemetry"
	// and knowing why.
	env["OTEL_INJECTOR_LOG_LEVEL"] = "debug"
	for k, v := range opts.Env {
		env[k] = v
	}
	if opts.EndpointVariable != "" {
		env[opts.EndpointVariable] = env["OTEL_EXPORTER_OTLP_ENDPOINT"]
		delete(env, "OTEL_EXPORTER_OTLP_ENDPOINT")
	}
	if opts.ResourceAttributes != "" {
		env["OTEL_RESOURCE_ATTRIBUTES"] += "," + opts.ResourceAttributes
	}

	container := testutil.StartServiceContainerOpts(t, ctx, testutil.ServiceContainerOptions{
		DockerfilePath:  fmt.Sprintf("%s/Dockerfile.%s", opts.Dir, opts.Target.Format),
		BuildArgs:       buildArgs,
		ExposedPorts:    []string{"3000/tcp"},
		WaitPort:        "3000/tcp",
		WaitPath:        "/",
		Env:             env,
		HostAccessPorts: sink.HostAccessPorts(),
	})

	workload := &Workload{Sink: sink, Container: container}

	// Everything asserted here is observed outside the container, so a failure
	// otherwise says only "no telemetry" and nothing about why. The workload's
	// own output carries the injector's and the agent's diagnostics, which is
	// where the reason almost always is.
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		t.Logf("workload output:\n%s", testutil.ContainerLogs(t, ctx, container))
	})

	workload.requireSinkReachable(t, ctx, sink)
	return workload
}

// requireSinkReachable fails early, and with a usable message, when the
// workload cannot reach the sink.
//
// Without this an unreachable sink looks exactly like a broken package: the
// agent initializes, the workload serves traffic, and the test times out
// waiting for telemetry. Worse, the agent reports its own export failures
// through the logging pipeline it is trying to export, so nothing says so in
// the container output either.
func (w *Workload) requireSinkReachable(t *testing.T, ctx context.Context, sink *otelsink.Sink) {
	t.Helper()

	endpoint := sink.Env()["OTEL_EXPORTER_OTLP_ENDPOINT"]
	code, output := testutil.ExecInContainer(t, ctx, w.Container,
		"curl", "--silent", "--show-error", "--max-time", "10",
		"--output", "/dev/null", "--write-out", "%{http_code}",
		"-X", "POST", endpoint+"/v1/traces")

	// Any HTTP status proves the connection completed; the sink rejecting an
	// empty body is fine. Only a transport failure matters here.
	require.Equal(t, 0, code,
		"the workload cannot reach the sink at %s: %s\n\n"+
			"On a remote or VM-backed Docker daemon (Colima, Docker Desktop, a remote host) the\n"+
			"sink listens on the test machine's loopback while the container resolves\n"+
			"host.testcontainers.internal through a tunnel that may not reach it. These suites\n"+
			"are meant to run against a local daemon, which is what CI uses.",
		endpoint, output)
}

// Drive sends n requests to the workload, each of which should exercise the
// instrumented code paths in the test application.
func (w *Workload) Drive(t *testing.T, ctx context.Context, n int) {
	t.Helper()
	for range n {
		status := testutil.ContainerHTTPGet(t, ctx, w.Container, "3000/tcp", "/")
		assert.Equal(t, 200, status)
	}
}

// AssertPackageAttributes checks the resource attributes that identify which
// OS package instrumented the process.
//
// These are this repository's own addition, set by the entry point before the
// SDK starts, and they are what lets a telemetry regression be traced back to
// a package upgrade. Nothing else in the stack would notice if they stopped
// being emitted, so they are asserted end to end rather than only in the
// package payload.
//
// The check reads the resource off whichever signals arrived rather than off
// traces specifically, because the resource is the same on all three and the
// languages differ in which signals a minimal workload produces.
func (w *Workload) AssertPackageAttributes(t *testing.T, component, packageName string) {
	t.Helper()

	resources := w.Resources(t)
	require.NotEmpty(t, resources, "no telemetry reached the sink at all")

	wantVersion := PackageVersion(t, component)
	assertResourceAttribute(t, resources, "dash0.package.name", packageName)
	assertResourceAttribute(t, resources, "dash0.package.version", wantVersion)
}

// Resources returns the resource of every signal that reached the sink.
func (w *Workload) Resources(t *testing.T) []*resourcepb.Resource {
	t.Helper()

	var resources []*resourcepb.Resource
	for _, span := range w.Sink.Traces(t).Spans() {
		resources = append(resources, span.Resource)
	}
	for _, metric := range w.Sink.Metrics(t).Metrics() {
		resources = append(resources, metric.Resource)
	}
	for _, record := range w.Sink.Logs(t).Records() {
		resources = append(resources, record.Resource)
	}
	return resources
}

func assertResourceAttribute(t *testing.T, resources []*resourcepb.Resource, key, want string) {
	t.Helper()

	seen := map[string]bool{}
	for _, resource := range resources {
		for _, attribute := range resource.GetAttributes() {
			if attribute.GetKey() != key {
				continue
			}
			value := otelsink.AttrString(attribute.GetValue())
			if value == want {
				return
			}
			seen[value] = true
		}
	}

	assert.Fail(t, "missing resource attribute",
		"no telemetry carries %s=%q; values seen for that key: %v", key, want, slices.Sorted(maps.Keys(seen)))
}

// AssertServiceName checks the workload reports the service name configured
// through the injector's default_env.conf, which is the simplest end-to-end
// proof that the drop-in environment reached the process.
func (w *Workload) AssertServiceName(t *testing.T, serviceName string) {
	t.Helper()

	w.AssertResourceAttribute(t, "service.name", serviceName)
}

// AssertResourceAttribute checks that some telemetry that reached the sink
// carries the resource attribute key with the value want.
func (w *Workload) AssertResourceAttribute(t *testing.T, key, want string) {
	t.Helper()

	resources := w.Resources(t)
	require.NotEmpty(t, resources, "no telemetry reached the sink at all")
	assertResourceAttribute(t, resources, key, want)
}

// AssertInstrumented checks that the workload was actually instrumented rather
// than merely started: a span carrying the configured service.name can only
// exist if the injector loaded the agent into a process that does not require
// it itself.
func (w *Workload) AssertInstrumented(t *testing.T, serviceName string) *otelsink.Traces {
	t.Helper()

	traces := w.Sink.WaitForTraces(t, ExportTimeout, func(tr *otelsink.Traces) bool {
		return tr.WithResourceAttribute("service.name", serviceName).Len() > 0
	})
	spans := traces.WithResourceAttribute("service.name", serviceName).Spans()
	require.NotEmpty(t, spans, "no spans for service.name=%s", serviceName)
	return traces
}

// PinnedRelease returns the version in a component's release.txt exactly as
// written, leading "v" included, which is what a component fetched by release
// tag is pinned to.
func PinnedRelease(t *testing.T, component string) string {
	t.Helper()

	release := pinnedValue(t, filepath.Join(
		testutil.RepoRoot(t), "packaging", "common", component, "release.txt"))
	require.NotEmpty(t, release, "%s: no release.txt pin", component)
	return release
}

// PackageVersion reads a component's version pins directly, so a package
// reporting a version it was not built from is caught rather than assumed.
func PackageVersion(t *testing.T, component string) string {
	t.Helper()

	dir := filepath.Join(testutil.RepoRoot(t), "packaging", "common", component)
	version := pinnedValue(t, filepath.Join(dir, "release.txt"))
	if version == "" {
		ref := pinnedValue(t, filepath.Join(dir, "git-ref.txt"))
		version = strings.TrimPrefix(strings.TrimPrefix(ref, "refs/tags/"), "v")
	}
	version = strings.TrimPrefix(version, "v")
	release := pinnedValue(t, filepath.Join(dir, "revision.txt"))
	require.NotEmpty(t, version, "%s: no version pin", component)
	require.NotEmpty(t, release, "%s: no revision pin", component)

	return version + "-" + release
}

// pinnedValue returns the version a pin file pins, or "" when the file does not
// exist. It shares the build's parser, so a pin the build refuses fails here
// too.
func pinnedValue(t *testing.T, path string) string {
	t.Helper()

	pin, err := fetch.ReadReleasePin(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	require.NoError(t, err)
	return pin.Version
}

// Name identifies a target in subtest names and in E2E_TARGET, such as
// rpm/fedora-41.
func (t Target) Name() string {
	return t.Format + "/" + t.Slug()
}

var (
	// mainRuns is set by Main, so Run can refuse E2E_TARGET in a suite whose
	// TestMain would not check it.
	mainRuns bool

	// offered holds the name of every target passed to Run in this test
	// binary, so Main can tell whether E2E_TARGET names one of them.
	offeredMu sync.Mutex
	offered   = map[string]bool{}
)

// Main runs a suite's tests, and every suite calls it from its TestMain.
//
// With E2E_TARGET set, it fails the suite when no call to Run was given a
// target of that name, so a misspelled target fails rather than skipping every
// test and passing. The check is on the whole suite, not on each call to Run,
// because some tests cover only part of the suite's matrix.
func Main(m *testing.M) {
	mainRuns = true
	code := m.Run()

	only := os.Getenv("E2E_TARGET")
	if only != "" && os.Getenv("E2E_LIST") == "" && len(offered) > 0 && !offered[only] {
		fmt.Fprintf(os.Stderr, "FAIL: E2E_TARGET=%s names none of the targets the tests that ran cover: %s\n",
			only, strings.Join(slices.Sorted(maps.Keys(offered)), ", "))
		code = 1
	}
	os.Exit(code)
}

// Run executes fn for every target, grouped by format so a failure names the
// format and base image it happened on.
//
// CI runs each target in its own job. With E2E_LIST set, Run prints every
// target as an "e2e-target <name>" line and runs none, which is how CI builds
// its job matrix. With E2E_TARGET set, Run runs only the target of that name,
// and Main fails the suite if no call to Run has one.
func Run(t *testing.T, targets []Target, fn func(t *testing.T, target Target)) {
	t.Helper()

	only := os.Getenv("E2E_TARGET")
	if only != "" && !mainRuns {
		t.Fatal("E2E_TARGET is set, but the suite's TestMain does not call harness.Main, " +
			"so a target name that matches nothing would pass unnoticed")
	}

	for _, target := range targets {
		if os.Getenv("E2E_LIST") != "" {
			fmt.Println("e2e-target", target.Name())
			continue
		}
		offeredMu.Lock()
		offered[target.Name()] = true
		offeredMu.Unlock()
		if only != "" && only != target.Name() {
			continue
		}
		t.Run(target.Name(), func(t *testing.T) {
			t.Parallel()
			fn(t, target)
		})
	}
}
