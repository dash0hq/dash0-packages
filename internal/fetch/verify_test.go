// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTemp writes content to a file in t.TempDir and returns its path.
func writeTemp(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "payload")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// flip returns content with one bit of the first byte inverted. A single
// flipped bit is the weakest tampering a digest check must still catch.
func flip(content []byte) []byte {
	out := make([]byte, len(content))
	copy(out, content)
	out[0] ^= 0x01
	return out
}

func TestVerifySHA256(t *testing.T) {
	content := []byte("dash0 packages")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])

	t.Run("matching digest", func(t *testing.T) {
		if err := VerifySHA256(writeTemp(t, content), digest); err != nil {
			t.Fatalf("want accept, got %v", err)
		}
	})

	t.Run("sha256 prefix accepted", func(t *testing.T) {
		if err := VerifySHA256(writeTemp(t, content), "sha256:"+digest); err != nil {
			t.Fatalf("want accept, got %v", err)
		}
	})

	t.Run("uppercase digest accepted", func(t *testing.T) {
		upper := make([]byte, 0, len(digest))
		for _, c := range []byte(digest) {
			if c >= 'a' && c <= 'f' {
				c -= 'a' - 'A'
			}
			upper = append(upper, c)
		}
		if err := VerifySHA256(writeTemp(t, content), string(upper)); err != nil {
			t.Fatalf("want accept, got %v", err)
		}
	})

	t.Run("flipped bit rejected", func(t *testing.T) {
		if err := VerifySHA256(writeTemp(t, flip(content)), digest); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("truncated payload rejected", func(t *testing.T) {
		if err := VerifySHA256(writeTemp(t, content[:len(content)-1]), digest); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("empty expected digest rejected", func(t *testing.T) {
		// An empty digest must never be treated as "nothing to check".
		if err := VerifySHA256(writeTemp(t, content), ""); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("missing file rejected", func(t *testing.T) {
		if err := VerifySHA256(filepath.Join(t.TempDir(), "absent"), digest); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("a failure to read reports against the name, not the path", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "agent.jar.1234.part")
		err := verifySHA256As(path, "/usr/lib/opentelemetry/java/agent.jar", digest)
		if err == nil {
			t.Fatal("want reject, got accept")
		}
		if !strings.Contains(err.Error(), "/usr/lib/opentelemetry/java/agent.jar") {
			t.Errorf("the message does not name the file the caller asked about: %v", err)
		}
		if strings.Contains(err.Error(), path) {
			t.Errorf("the message names the temporary, which is already gone: %v", err)
		}
	})
}

func TestVerifySRI(t *testing.T) {
	content := []byte("dash0 packages")
	sum512 := sha512.Sum512(content)
	sri512 := "sha512-" + base64.StdEncoding.EncodeToString(sum512[:])
	sum256 := sha256.Sum256(content)
	sri256 := "sha256-" + base64.StdEncoding.EncodeToString(sum256[:])

	t.Run("matching sha512", func(t *testing.T) {
		if err := VerifySRI(writeTemp(t, content), sri512); err != nil {
			t.Fatalf("want accept, got %v", err)
		}
	})

	t.Run("matching sha256", func(t *testing.T) {
		if err := VerifySRI(writeTemp(t, content), sri256); err != nil {
			t.Fatalf("want accept, got %v", err)
		}
	})

	t.Run("flipped bit rejected", func(t *testing.T) {
		if err := VerifySRI(writeTemp(t, flip(content)), sri512); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("digest of a different algorithm rejected", func(t *testing.T) {
		// The sha256 body under a sha512 label must not pass.
		mismatched := "sha512-" + base64.StdEncoding.EncodeToString(sum256[:])
		if err := VerifySRI(writeTemp(t, content), mismatched); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("unknown algorithm rejected", func(t *testing.T) {
		if err := VerifySRI(writeTemp(t, content), "md5-abc"); err == nil {
			t.Fatal("want reject, got accept")
		}
	})

	t.Run("malformed integrity rejected", func(t *testing.T) {
		for _, integrity := range []string{"", "sha512", "abcdef"} {
			if err := VerifySRI(writeTemp(t, content), integrity); err == nil {
				t.Fatalf("want reject for %q, got accept", integrity)
			}
		}
	})
}
