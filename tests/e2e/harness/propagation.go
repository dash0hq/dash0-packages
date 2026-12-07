// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-packaging/testutil/otelsink"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

// PropagationCase is one set of inbound headers and the context the workload's
// SERVER span has to continue.
type PropagationCase struct {
	Name    string
	Headers map[string]string
	// WantTraceID and WantParentSpanID are lowercase hex.
	WantTraceID      string
	WantParentSpanID string
	// OtherTraceIDs are trace IDs also present in the headers that the span
	// must not continue. A span on one of them names the propagator that won
	// when it should not have.
	OtherTraceIDs []string
}

// PropagationCases returns the cases every language suite asserts against the
// tracecontext,baggage,xray default. Each call draws fresh IDs, so cases sent
// to the same workload never match each other's spans.
//
// The X-Ray headers are shaped the way an AWS Application Load Balancer sends
// them. xray comes after tracecontext in the propagator list, so when both
// headers carry a valid context the X-Ray one wins.
func PropagationCases() []PropagationCase {
	tp := newContext()
	xr := newContext()
	both := PropagationCase{
		Name: "traceparent and X-Ray: X-Ray wins",
		Headers: map[string]string{
			"traceparent":     tp.traceparent(),
			"X-Amzn-Trace-Id": fmt.Sprintf("Root=%s;Parent=%s;Sampled=1", xr.xrayRoot(), xr.spanID),
		},
		WantTraceID:      xr.traceID,
		WantParentSpanID: xr.spanID,
		OtherTraceIDs:    []string{tp.traceID},
	}

	self := newContext()
	xr = newContext()
	withSelf := PropagationCase{
		Name: "X-Ray with Self: still extracted",
		Headers: map[string]string{
			"X-Amzn-Trace-Id": fmt.Sprintf("Self=%s;Root=%s;Parent=%s;Sampled=1",
				self.xrayRoot(), xr.xrayRoot(), xr.spanID),
		},
		WantTraceID:      xr.traceID,
		WantParentSpanID: xr.spanID,
		OtherTraceIDs:    []string{self.traceID},
	}

	// The X-Ray propagator ignores a header without Parent, so this case passes
	// whether or not xray is configured. Cases 1 and 2 are the ones that fail
	// when it is missing.
	tp = newContext()
	xr = newContext()
	rootOnly := PropagationCase{
		Name: "X-Ray Root without Parent: traceparent kept",
		Headers: map[string]string{
			"traceparent":     tp.traceparent(),
			"X-Amzn-Trace-Id": fmt.Sprintf("Root=%s", xr.xrayRoot()),
		},
		WantTraceID:      tp.traceID,
		WantParentSpanID: tp.spanID,
		OtherTraceIDs:    []string{xr.traceID},
	}

	return []PropagationCase{both, withSelf, rootOnly}
}

// AssertPropagation sends each case to the workload and checks that a SERVER
// span continues the trace the case expects, with the expected parent.
func (w *Workload) AssertPropagation(t *testing.T, ctx context.Context, cases []PropagationCase) {
	t.Helper()

	for _, c := range cases {
		status := w.Get(t, ctx, "/", c.Headers)
		assert.Equal(t, 200, status, "%s: request failed", c.Name)
	}

	for _, c := range cases {
		w.awaitContinuation(t, c)
	}
}

// pollInterval is how often awaitContinuation re-reads the sink.
const pollInterval = 200 * time.Millisecond

// awaitContinuation polls the sink until a SERVER span continues the case's
// trace and parent. It fails as soon as a SERVER span lands on one of the
// case's OtherTraceIDs, which means the wrong propagator won, and on timeout
// lists the SERVER spans that did arrive.
//
// It waits for the exact pair rather than any span on the trace because a
// workload can serve nested requests on the same trace, and the inner SERVER
// span, whose parent is a CLIENT span, ends and is exported first.
func (w *Workload) awaitContinuation(t *testing.T, c PropagationCase) {
	t.Helper()

	deadline := time.Now().Add(ExportTimeout)
	for {
		spans := w.Sink.Traces(t).WithKind(tracepb.Span_SPAN_KIND_SERVER).Spans()
		for _, sv := range spans {
			if traceID(sv) == c.WantTraceID && parentID(sv) == c.WantParentSpanID {
				return
			}
		}

		if wrong := onTraces(spans, c.OtherTraceIDs); len(wrong) > 0 {
			assert.Fail(t, "SERVER span continued the wrong context",
				"%s\nheaders: %v\nwant: trace %s parent %s\ngot: %s",
				c.Name, c.Headers, c.WantTraceID, c.WantParentSpanID, describe(wrong))
			return
		}

		if time.Now().After(deadline) {
			assert.Fail(t, "no SERVER span continued the expected context",
				"%s after %s\nheaders: %v\nwant: trace %s parent %s\nSERVER spans seen: %s",
				c.Name, ExportTimeout, c.Headers, c.WantTraceID, c.WantParentSpanID, describe(spans))
			return
		}
		time.Sleep(pollInterval)
	}
}

func onTraces(spans []otelsink.SpanView, traceIDs []string) []otelsink.SpanView {
	var out []otelsink.SpanView
	for _, sv := range spans {
		if slices.Contains(traceIDs, traceID(sv)) {
			out = append(out, sv)
		}
	}
	return out
}

func describe(spans []otelsink.SpanView) string {
	if len(spans) == 0 {
		return "none"
	}
	var parts []string
	for _, sv := range spans {
		parts = append(parts, fmt.Sprintf("%q trace %s parent %s", sv.Span.GetName(), traceID(sv), parentID(sv)))
	}
	return strings.Join(parts, "; ")
}

func traceID(sv otelsink.SpanView) string  { return hex.EncodeToString(sv.Span.GetTraceId()) }
func parentID(sv otelsink.SpanView) string { return hex.EncodeToString(sv.Span.GetParentSpanId()) }

// Get sends a GET with the given headers to the workload and returns the
// response status.
func (w *Workload) Get(t *testing.T, ctx context.Context, path string, headers map[string]string) int {
	t.Helper()

	host, err := w.Container.Host(ctx)
	require.NoError(t, err)
	port, err := w.Container.MappedPort(ctx, "3000/tcp")
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("http://%s:%s%s", host, port.Port(), path), nil)
	require.NoError(t, err)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	return resp.StatusCode
}

// spanContext is a random, sampled trace ID and span ID in lowercase hex.
type spanContext struct {
	traceID string
	spanID  string
}

func newContext() spanContext {
	return spanContext{traceID: randomHex(16), spanID: randomHex(8)}
}

func (c spanContext) traceparent() string {
	return fmt.Sprintf("00-%s-%s-01", c.traceID, c.spanID)
}

// xrayRoot formats the trace ID as an X-Ray Root: the first 8 hex digits are
// the epoch field, the remaining 24 the unique part.
func (c spanContext) xrayRoot() string {
	return fmt.Sprintf("1-%s-%s", c.traceID[:8], c.traceID[8:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
