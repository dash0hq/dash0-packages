// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"strings"
)

// VerifySHA256 checks a file against a hex-encoded SHA-256 digest, with or
// without a "sha256:" prefix.
func VerifySHA256(path, want string) error {
	return verifySHA256As(path, path, want)
}

func verifySHA256As(path, name, want string) error {
	want = strings.TrimPrefix(strings.TrimSpace(want), "sha256:")
	if want == "" {
		return fmt.Errorf("no expected digest for %s", name)
	}

	sum, err := hashFile(path, name, sha256.New())
	if err != nil {
		return err
	}

	got := hex.EncodeToString(sum)
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("sha256 mismatch for %s: got %s, want %s", name, got, want)
	}
	return nil
}

// VerifySRI checks a file against a Subresource Integrity string of the form
// "sha512-<base64>", which is what npm publishes as dist.integrity.
func VerifySRI(path, integrity string) error {
	algo, wantB64, ok := strings.Cut(strings.TrimSpace(integrity), "-")
	if !ok {
		return fmt.Errorf("malformed integrity string for %s: %q", path, integrity)
	}

	var h hash.Hash
	switch algo {
	case "sha512":
		h = sha512.New()
	case "sha256":
		h = sha256.New()
	default:
		return fmt.Errorf("unsupported integrity algorithm %q for %s", algo, path)
	}

	sum, err := hashFile(path, path, h)
	if err != nil {
		return err
	}

	got := base64.StdEncoding.EncodeToString(sum)
	if got != wantB64 {
		return fmt.Errorf("integrity mismatch for %s: got %s-%s, want %s", path, algo, got, integrity)
	}
	return nil
}

func hashFile(path, name string, h hash.Hash) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return nil, fmt.Errorf("opening %s for hashing: %w", name, err)
	}
	defer f.Close()

	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("hashing %s: %w", name, err)
	}
	return h.Sum(nil), nil
}
