// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package harness

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	traceparentPattern = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-01$`)
	xrayRootPattern    = regexp.MustCompile(`^1-([0-9a-f]{8})-([0-9a-f]{24})$`)
)

func TestPropagationCasesMatchTheirHeaders(t *testing.T) {
	for _, c := range PropagationCases() {
		t.Run(c.Name, func(t *testing.T) {
			contexts := map[string]string{}

			if tp, ok := c.Headers["traceparent"]; ok {
				m := traceparentPattern.FindStringSubmatch(tp)
				require.NotNil(t, m, "malformed traceparent %q", tp)
				contexts[m[1]] = m[2]
			}

			xray := parseXRay(t, c.Headers["X-Amzn-Trace-Id"])
			if root, ok := xray["Root"]; ok {
				contexts[root] = xray["Parent"]
			}
			if self, ok := xray["Self"]; ok {
				contexts[self] = ""
			}

			parent, ok := contexts[c.WantTraceID]
			require.True(t, ok, "the wanted trace ID is in no header")
			assert.Equal(t, c.WantParentSpanID, parent)

			for _, other := range c.OtherTraceIDs {
				assert.Contains(t, contexts, other, "an unwanted trace ID is in no header")
				assert.NotEqual(t, c.WantTraceID, other)
			}
			assert.Len(t, contexts, 1+len(c.OtherTraceIDs), "a header carries a trace ID the case does not name")
		})
	}
}

// TestPropagationCasesExpectTheRightWinner fixes which header each case expects
// the composite to honor: xray comes after tracecontext, so a complete X-Ray
// context wins, and an X-Ray header without Parent is ignored.
func TestPropagationCasesExpectTheRightWinner(t *testing.T) {
	winners := map[string]string{
		"traceparent and X-Ray: X-Ray wins":           "Root",
		"X-Ray with Self: still extracted":            "Root",
		"X-Ray Root without Parent: traceparent kept": "traceparent",
	}

	cases := PropagationCases()
	require.Len(t, cases, len(winners))
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			winner, ok := winners[c.Name]
			require.True(t, ok, "no expected winner for this case")

			var want string
			switch winner {
			case "traceparent":
				m := traceparentPattern.FindStringSubmatch(c.Headers["traceparent"])
				require.NotNil(t, m)
				want = m[1]
			case "Root":
				want = parseXRay(t, c.Headers["X-Amzn-Trace-Id"])["Root"]
			}
			assert.Equal(t, want, c.WantTraceID, "the case expects the wrong header to win")
		})
	}
}

func TestPropagationCasesDrawFreshIDs(t *testing.T) {
	first, second := PropagationCases(), PropagationCases()
	for i := range first {
		assert.NotEqual(t, first[i].WantTraceID, second[i].WantTraceID)
	}
}

// parseXRay returns the fields of an X-Amzn-Trace-Id header, with Root and
// Self converted to OTel trace IDs.
func parseXRay(t *testing.T, header string) map[string]string {
	t.Helper()

	fields := map[string]string{}
	if header == "" {
		return fields
	}
	for part := range strings.SplitSeq(header, ";") {
		key, value, ok := strings.Cut(part, "=")
		require.True(t, ok, "malformed X-Ray field %q", part)
		if key == "Root" || key == "Self" {
			m := xrayRootPattern.FindStringSubmatch(value)
			require.NotNil(t, m, "malformed X-Ray %s %q", key, value)
			value = m[1] + m[2]
		}
		fields[key] = value
	}
	return fields
}
