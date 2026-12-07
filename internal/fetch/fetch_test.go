// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadPinnedVersion(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
		wantErr bool
	}{
		{
			name:    "renovate annotated pin",
			content: "# renovate: datasource=npm depName=@dash0/opentelemetry\n4.2.13\n",
			want:    "4.2.13",
		},
		{name: "bare version", content: "1.0.0", want: "1.0.0"},
		{name: "surrounding whitespace trimmed", content: "\n  1.0.0  \n\n", want: "1.0.0"},
		{name: "leading v preserved", content: "v0.11.0\n", want: "v0.11.0"},
		{
			// Two versions in one pin are ambiguous, so neither is picked.
			name:    "disagreeing versions",
			content: "1.0.0\n2.0.0\n",
			wantErr: true,
		},
		{
			// The digests would be dropped unchecked.
			name:    "asset digests",
			content: "v0.1.0 " + strings.Repeat("a", 64) + " javaagent\n",
			wantErr: true,
		},
		{name: "comments only", content: "# renovate: ...\n\n", wantErr: true},
		{name: "empty file", content: "", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "release.txt")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}

			got, err := ReadPinnedVersion(path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadPinnedVersionMissingFile(t *testing.T) {
	if _, err := ReadPinnedVersion(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Fatal("want error, got nil")
	}
}

func TestReadReleasePin(t *testing.T) {
	const (
		x64   = "e10f3e7de9f4c1c016386510a20f29e09b5c574004f3d5d56088779a7bab5b64"
		arm64 = "5609969283079bac80293155c42a8959e3c46098a974c88dd6e7eeb18663351f"
		ann   = "# renovate: datasource=github-release-attachments depName=dash0hq/x\n"
	)
	cases := []struct {
		name    string
		content string
		want    ReleasePin
		wantErr string
	}{
		{
			name:    "one line per asset",
			content: ann + "v1.0.0 " + x64 + " linux-x64\n" + ann + "v1.0.0 " + arm64 + " linux-arm64\n",
			want: ReleasePin{Version: "v1.0.0", SHA256: map[string]string{
				"linux-x64": x64, "linux-arm64": arm64,
			}},
		},
		{name: "bare version", content: "4.2.13\n", want: ReleasePin{Version: "4.2.13"}},
		{
			name:    "assets of different versions",
			content: "v1.0.0 " + x64 + " linux-x64\nv1.0.1 " + arm64 + " linux-arm64\n",
			wantErr: "pins both v1.0.0 and v1.0.1",
		},
		{
			name:    "label pinned twice",
			content: "v1.0.0 " + x64 + " linux-x64\nv1.0.0 " + arm64 + " linux-x64\n",
			wantErr: "pinned twice",
		},
		{
			name:    "bare version mixed with digests",
			content: "v1.0.0\nv1.0.0 " + x64 + " linux-x64\n",
			wantErr: "mixes",
		},
		{
			name:    "digest with a prefix",
			content: "v1.0.0 sha256:" + x64 + " linux-x64\n",
			wantErr: "not a lowercase hex SHA-256",
		},
		{
			name:    "digest without a label",
			content: "v1.0.0 " + x64 + "\n",
			wantErr: "neither a version",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "release.txt")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}

			got, err := ReadReleasePin(path)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != tc.want.Version || !maps.Equal(got.SHA256, tc.want.SHA256) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAssetSHA256Missing(t *testing.T) {
	pin := ReleasePin{Version: "v1.0.0", SHA256: map[string]string{"linux-x64": "00"}}
	if _, err := pin.AssetSHA256("linux-arm64"); err == nil || !strings.Contains(err.Error(), "linux-arm64") {
		t.Fatalf("want the missing label named, got %v", err)
	}
}

func TestContentVersion(t *testing.T) {
	cases := []struct {
		name    string
		version string
		want    string
		wantErr bool
	}{
		{name: "plain version", version: "4.2.13", want: "4.2.13"},
		{name: "plain tag", version: "v0.1.0", want: "v0.1.0"},
		{name: "git snapshot", version: "0.1.0+git.8a67bb85", want: "0.1.0+git.8a67bb85"},
		{name: "rollback", version: "4.2.14+really4.2.13", want: "4.2.13"},
		{name: "rollback of a tag", version: "v0.2.0+really0.1.0", want: "v0.1.0"},
		{name: "rollback of a tag spelled with v", version: "v0.2.0+reallyv0.1.0", want: "v0.1.0"},
		{
			name:    "rollback of a git snapshot",
			version: "0.1.0+git.ffee1234+really0.1.0+git.8a67bb85",
			want:    "0.1.0+git.8a67bb85",
		},
		{
			// A second rollback has to sort above the first, so it appends.
			name:    "rollback of a rollback",
			version: "4.2.14+really4.2.13+really4.2.12",
			want:    "4.2.12",
		},
		{name: "nothing after the marker", version: "4.2.14+really", wantErr: true},
		{name: "nothing before the marker", version: "+really4.2.13", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ContentVersion(tc.version)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("want error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
