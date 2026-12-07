// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	testOwner   = "dash0hq"
	testRepo    = "opentelemetry-java-distribution"
	testTag     = "v0.1.0"
	testAsset   = "dash0-opentelemetry-javaagent-0.1.0.jar"
	testAssetID = 1
)

var (
	releasePath = fmt.Sprintf("/repos/%s/%s/releases/tags/%s", testOwner, testRepo, testTag)
	assetPath   = fmt.Sprintf("/repos/%s/%s/releases/assets/%d", testOwner, testRepo, testAssetID)
)

// releaseServer stands in for GitHub: it serves one release's metadata at the
// Releases API path and the asset itself at the API asset path, with a digest
// the caller chooses so a mismatch can be exercised.
func releaseServer(t *testing.T, body, digest string, draft bool, tagName string) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case releasePath:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tagName,
				"draft":    draft,
				"assets": []map[string]any{{
					"id":     testAssetID,
					"name":   testAsset,
					"digest": digest,
				}},
			})
		case assetPath:
			if accept := r.Header.Get("Accept"); accept != "application/octet-stream" {
				t.Errorf("asset request sent Accept %q, want application/octet-stream", accept)
			}
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sha256Of(body string) string {
	return "sha256:" + hexSHA256(body)
}

func hexSHA256(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func TestGitHubRelease(t *testing.T) {
	const body = "not really a jar"
	pinned := hexSHA256(body)

	t.Run("downloads and verifies the asset", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), false, testTag)
		dest := filepath.Join(t.TempDir(), "nested", "agent.jar")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err != nil {
			t.Fatalf("want success, got %v", err)
		}

		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("reading the downloaded asset: %v", err)
		}
		if string(got) != body {
			t.Fatalf("got %q, want %q", got, body)
		}
	})

	t.Run("a pin with a sha256: prefix is accepted", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), false, testTag)
		dest := filepath.Join(t.TempDir(), "agent.jar")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: "sha256:" + pinned,
			DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err != nil {
			t.Fatalf("want success, got %v", err)
		}
	})

	t.Run("a pin that is not a SHA-256 is refused", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), false, testTag)

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned[:63],
			DestFile: filepath.Join(t.TempDir(), "agent.jar"), Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err == nil || !strings.Contains(err.Error(), "not a hex SHA-256") {
			t.Fatalf("want the malformed pin refused, got %v", err)
		}
	})

	t.Run("the destination carries the requested mode", func(t *testing.T) {
		for _, want := range []os.FileMode{0o644, 0o600} {
			srv := releaseServer(t, body, sha256Of(body), false, testTag)
			dest := filepath.Join(t.TempDir(), "agent.jar")

			err := GitHubRelease(t.Context(), GitHubReleaseOptions{
				Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
				DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: want,
			})
			if err != nil {
				t.Fatalf("want success, got %v", err)
			}

			info, err := os.Stat(dest)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != want {
				t.Errorf("mode %04o, want %04o", got, want)
			}
		}
	})

	t.Run("Mode is required", func(t *testing.T) {
		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: filepath.Join(t.TempDir(), "agent.jar"),
		})
		if err == nil || !strings.Contains(err.Error(), "Mode") {
			t.Fatalf("want Mode named as required, got %v", err)
		}
	})

	t.Run("SHA256 is required", func(t *testing.T) {
		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset,
			DestFile: filepath.Join(t.TempDir(), "agent.jar"), Mode: 0o644,
		})
		if err == nil || !strings.Contains(err.Error(), "SHA256") {
			t.Fatalf("want SHA256 named as required, got %v", err)
		}
	})

	// An asset uploaded again, or a tag moved, comes with a digest GitHub
	// computed for the new content. The pin is what catches it.
	t.Run("a reported digest that differs from the pin is rejected", func(t *testing.T) {
		const replaced = "a replaced jar"
		srv := releaseServer(t, replaced, sha256Of(replaced), false, testTag)
		dest := filepath.Join(t.TempDir(), "agent.jar")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err == nil || !strings.Contains(err.Error(), "uploaded again or the tag moved") {
			t.Fatalf("want the pin to reject the replaced asset, got %v", err)
		}
		if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
			t.Fatal("the replaced asset was written")
		}
	})

	// A download that does not match the pin must not be left behind for a
	// later step to package.
	t.Run("a download that differs from the pin is rejected, leaving nothing behind", func(t *testing.T) {
		srv := releaseServer(t, "corrupted in transit", sha256Of(body), false, testTag)
		dir := t.TempDir()
		dest := filepath.Join(dir, "agent.jar")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("want a digest mismatch, got %v", err)
		}
		if !strings.Contains(err.Error(), dest) || strings.Contains(err.Error(), ".part") {
			t.Errorf("want the mismatch reported against %s, got %v", dest, err)
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			t.Errorf("a rejected download survived as %s", entry.Name())
		}
	})

	t.Run("DestFile is required", func(t *testing.T) {
		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
		})
		if err == nil || !strings.Contains(err.Error(), "DestFile") {
			t.Fatalf("want DestFile named as required, got %v", err)
		}
	})

	// The pin is the check, so an asset GitHub reports no digest for is still
	// verified.
	t.Run("an asset with no reported digest is verified against the pin", func(t *testing.T) {
		srv := releaseServer(t, body, "", false, testTag)
		dest := filepath.Join(t.TempDir(), "agent.jar")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err != nil {
			t.Fatalf("want success, got %v", err)
		}
		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatalf("reading the downloaded asset: %v", err)
		}
		if string(got) != body {
			t.Fatalf("got %q, want %q", got, body)
		}
	})

	t.Run("an asset with no reported digest that differs from the pin is refused", func(t *testing.T) {
		srv := releaseServer(t, "tampered", "", false, testTag)
		dest := filepath.Join(t.TempDir(), "agent.jar")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: dest, Client: srv.Client(), API: srv.URL, Mode: 0o644,
		})
		if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
			t.Fatalf("want a sha256 mismatch, got %v", err)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("want no file at %s, got %v", dest, err)
		}
	})

	t.Run("a release carrying another tag is rejected", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), false, "v9.9.9")

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: filepath.Join(t.TempDir(), "agent.jar"), Mode: 0o644,
			Client: srv.Client(), API: srv.URL,
		})
		if err == nil || !strings.Contains(err.Error(), "v9.9.9") {
			t.Fatalf("want a tag mismatch, got %v", err)
		}
	})

	t.Run("a draft release is rejected", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), true, testTag)

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: pinned,
			DestFile: filepath.Join(t.TempDir(), "agent.jar"), Mode: 0o644,
			Client: srv.Client(), API: srv.URL,
		})
		if err == nil || !strings.Contains(err.Error(), "still a draft") {
			t.Fatalf("want a draft refusal, got %v", err)
		}
	})

	t.Run("a missing asset names the ones that exist", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), false, testTag)

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: testTag,
			Asset: "dash0-opentelemetry-javaagent-0.2.0.jar", SHA256: pinned,
			DestFile: filepath.Join(t.TempDir(), "agent.jar"), Mode: 0o644,
			Client: srv.Client(), API: srv.URL,
		})
		if err == nil || !strings.Contains(err.Error(), testAsset) {
			t.Fatalf("want the available assets listed, got %v", err)
		}
	})

	t.Run("an unknown release without a token suggests one", func(t *testing.T) {
		srv := releaseServer(t, body, sha256Of(body), false, testTag)

		err := GitHubRelease(t.Context(), GitHubReleaseOptions{
			Owner: testOwner, Repo: testRepo, Tag: "v0.0.0", Asset: testAsset, SHA256: pinned,
			DestFile: filepath.Join(t.TempDir(), "agent.jar"), Mode: 0o644,
			Client: srv.Client(), API: srv.URL,
		})
		if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
			t.Fatalf("want the private-repository hint, got %v", err)
		}
	})
}

func TestGitHubReleaseAuthenticates(t *testing.T) {
	const body, token = "not really a jar", "ghp_example"

	var paths, authorizations []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		if r.URL.Path == releasePath {
			_, _ = fmt.Fprintf(w,
				`{"tag_name":%q,"assets":[{"id":%d,"name":%q,"digest":%q}]}`,
				testTag, testAssetID, testAsset, sha256Of(body))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	err := GitHubRelease(t.Context(), GitHubReleaseOptions{
		Owner: testOwner, Repo: testRepo, Tag: testTag, Asset: testAsset, SHA256: hexSHA256(body),
		DestFile: filepath.Join(t.TempDir(), "agent.jar"), Mode: 0o644,
		Token: token, Client: srv.Client(), API: srv.URL,
	})
	if err != nil {
		t.Fatalf("want success, got %v", err)
	}

	if want := []string{releasePath, assetPath}; !slices.Equal(paths, want) {
		t.Fatalf("got requests %v, want %v (metadata then asset)", paths, want)
	}
	for i, got := range authorizations {
		if got != "Bearer "+token {
			t.Errorf("request %d sent Authorization %q, want the bearer token", i, got)
		}
	}
}

func TestGitHubToken(t *testing.T) {
	t.Run("prefers GITHUB_TOKEN", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", "from-actions")
		t.Setenv("GH_TOKEN", "from-gh")
		if got := GitHubToken(); got != "from-actions" {
			t.Fatalf("got %q, want from-actions", got)
		}
	})

	t.Run("falls back to GH_TOKEN", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("GH_TOKEN", "from-gh")
		if got := GitHubToken(); got != "from-gh" {
			t.Fatalf("got %q, want from-gh", got)
		}
	})

	t.Run("no token is not an error", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("GH_TOKEN", "  ")
		if got := GitHubToken(); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})
}
