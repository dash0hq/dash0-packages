// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// metadataServer serves one fixed npm metadata response.
func metadataServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNPMIntegrity(t *testing.T) {
	const integrity = "sha512-AAAA"

	t.Run("returns published integrity", func(t *testing.T) {
		srv := metadataServer(t, http.StatusOK,
			`{"version":"1.2.3","dist":{"integrity":"`+integrity+`"}}`)

		got, err := npmIntegrity(t.Context(), srv.Client(), srv.URL, "@dash0/opentelemetry", "1.2.3")
		if err != nil {
			t.Fatalf("want success, got %v", err)
		}
		if got != integrity {
			t.Fatalf("got %q, want %q", got, integrity)
		}
	})

	t.Run("version mismatch rejected", func(t *testing.T) {
		// The dangerous case: a digest that is valid, but for another release.
		srv := metadataServer(t, http.StatusOK,
			`{"version":"9.9.9","dist":{"integrity":"`+integrity+`"}}`)

		_, err := npmIntegrity(t.Context(), srv.Client(), srv.URL, "@dash0/opentelemetry", "1.2.3")
		if err == nil {
			t.Fatal("want reject, got accept")
		}
		if !strings.Contains(err.Error(), "9.9.9") {
			t.Fatalf("error should name the reported version, got %v", err)
		}
	})

	t.Run("missing integrity rejected", func(t *testing.T) {
		srv := metadataServer(t, http.StatusOK, `{"version":"1.2.3","dist":{}}`)

		if _, err := npmIntegrity(t.Context(), srv.Client(), srv.URL, "p", "1.2.3"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("http errors surface", func(t *testing.T) {
		for _, status := range []int{http.StatusNotFound, http.StatusInternalServerError} {
			srv := metadataServer(t, status, "")
			if _, err := npmIntegrity(t.Context(), srv.Client(), srv.URL, "p", "1.2.3"); err == nil {
				t.Fatalf("want reject for HTTP %d, got accept", status)
			}
		}
	})

	t.Run("malformed json rejected", func(t *testing.T) {
		srv := metadataServer(t, http.StatusOK, `{"version":`)

		if _, err := npmIntegrity(t.Context(), srv.Client(), srv.URL, "p", "1.2.3"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("cancelled context aborts", func(t *testing.T) {
		srv := metadataServer(t, http.StatusOK, `{"version":"1.2.3","dist":{"integrity":"x"}}`)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		if _, err := npmIntegrity(ctx, srv.Client(), srv.URL, "p", "1.2.3"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})
}

func TestNPMRequiresPackageAndVersion(t *testing.T) {
	// A range or an empty pin must fail before any process is spawned, so a
	// build cannot silently resolve to whatever is latest.
	for _, opts := range []NPMOptions{
		{Version: "1.2.3", DestDir: t.TempDir()},
		{Package: "p", DestDir: t.TempDir()},
	} {
		if err := NPM(t.Context(), opts); err == nil {
			t.Fatalf("want reject for %+v, got accept", opts)
		}
	}
}
