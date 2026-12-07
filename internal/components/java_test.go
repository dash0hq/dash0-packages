// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"

	"github.com/dash0hq/dash0-packages/internal/fetch"
)

func TestJavaAssetName(t *testing.T) {
	for _, tc := range []struct{ tag, want string }{
		{"v0.1.0", "dash0-opentelemetry-javaagent-0.1.0.jar"},
		{"0.1.0", "dash0-opentelemetry-javaagent-0.1.0.jar"},
		{"v1.20.3", "dash0-opentelemetry-javaagent-1.20.3.jar"},
	} {
		if got := javaAssetName(tc.tag); got != tc.want {
			t.Errorf("javaAssetName(%q) = %q, want %q", tc.tag, got, tc.want)
		}
	}
}

func TestJavaIsNoarch(t *testing.T) {
	if !Java.Noarch {
		t.Error("the Java package is per-architecture; its payload is one jar")
	}
}

func TestJavaAttributesTemplate(t *testing.T) {
	src := filepath.Join("..", "..", "packaging", "common", javaName, javaAttributesFileName)
	dst := filepath.Join(t.TempDir(), javaAttributesFileName)

	if err := expandTemplate(src, dst, map[string]string{
		"PACKAGE_NAME":    javaPackageName,
		"PACKAGE_VERSION": "0.1.0-1",
	}); err != nil {
		t.Fatalf("expanding %s: %v", src, err)
	}

	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"dash0.package.name=" + javaPackageName,
		"dash0.package.version=0.1.0-1",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("expanded file has no %q; it is:\n%s", want, data)
		}
	}
}

func TestJavaDropInNamesTheInstalledJar(t *testing.T) {
	dropIn := filepath.Join("..", "..", "packaging", "common", javaName, "injector.conf")
	data, err := os.ReadFile(dropIn)
	if err != nil {
		t.Fatal(err)
	}

	want := "jvm_auto_instrumentation_agent_path=" + javaInstallDir + "/" + javaAgentFileName
	if !strings.Contains(string(data), want) {
		t.Errorf("%s does not set %q; it is:\n%s", dropIn, want, data)
	}

	if strings.Contains(string(data), "jvm_auto_instrumentation_agent_path_prefix=") {
		t.Error("the Java key is a whole file name, not a prefix")
	}
}

func fakeAgentJar(t *testing.T) []byte {
	t.Helper()

	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	entry, err := archive.Create("META-INF/MANIFEST.MF")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(
		"Manifest-Version: 1.0\nImplementation-Version: dash0-0.1.0-otel-2.32.0\n")); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// releaseOf serves body as the agent jar of the release release.txt pins, with
// reported as the digest GitHub claims for it. It returns a config whose
// packaging directory holds a copy of this repository's Java directory, with the
// jar's digest pinned as pinned, so a test controls both sides of the comparison.
func releaseOf(t *testing.T, body []byte, reported, pinned string) builder.Config {
	t.Helper()

	// The release served is whichever one release.txt pins, so that a version
	// bump does not turn every test that fetches into a 404.
	committed, err := fetch.ReadReleasePin(filepath.Join("..", "..", "packaging", "common", javaName, "release.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return releaseOfPin(t, body, reported, pinned, committed.Version)
}

// releaseOfPin is releaseOf with pinVersion written as the version in
// release.txt. The release is served only at the tag that pinVersion fetches.
func releaseOfPin(t *testing.T, body []byte, reported, pinned, pinVersion string) builder.Config {
	t.Helper()

	tag, err := fetch.ContentVersion(pinVersion)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case fmt.Sprintf("/repos/%s/%s/releases/tags/%s", javaOwner, javaRepo, tag):
			_, _ = fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"id":1,"name":%q,"digest":%q}]}`,
				tag, javaAssetName(tag), "sha256:"+reported)
		case fmt.Sprintf("/repos/%s/%s/releases/assets/1", javaOwner, javaRepo):
			_, _ = w.Write(body)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	previous := javaReleaseAPI
	javaReleaseAPI = srv.URL
	t.Cleanup(func() { javaReleaseAPI = previous })

	// Only the Java directory is copied: it is all javaContents reads.
	cfg := packagingConfig(t)
	copied := filepath.Join(t.TempDir(), "packaging")
	if err := os.CopyFS(commonDir(builder.Config{PackagingDir: copied}, javaName),
		os.DirFS(commonDir(cfg, javaName))); err != nil {
		t.Fatal(err)
	}
	cfg.PackagingDir = copied
	pin := fmt.Sprintf("%s %s %s\n", pinVersion, pinned, javaAssetLabel)
	if err := os.WriteFile(filepath.Join(commonDir(cfg, javaName), "release.txt"), []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func packagingConfig(t *testing.T) builder.Config {
	t.Helper()

	dir, err := filepath.Abs(filepath.Join("..", "..", "packaging"))
	if err != nil {
		t.Fatal(err)
	}
	return builder.Config{Version: "0.1.0", Release: "1", PackagingDir: dir, Arch: "amd64"}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestJavaContents(t *testing.T) {
	jar := fakeAgentJar(t)
	cfg := releaseOf(t, jar, sha256Hex(jar), sha256Hex(jar))

	contents, cleanup, err := javaContents(cfg)
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	if err != nil {
		t.Fatalf("javaContents: %v", err)
	}

	destinations := map[string]*files.Content{}
	for _, c := range contents {
		destinations[c.Destination] = c
	}

	tree, ok := destinations[javaInstallDir]
	if !ok {
		t.Fatalf("nothing is installed at %s", javaInstallDir)
	}
	if tree.Type != "tree" {
		t.Errorf("%s is a %q, want a tree", javaInstallDir, tree.Type)
	}

	staged, err := os.ReadFile(filepath.Join(tree.Source, javaAgentFileName))
	if err != nil {
		t.Fatalf("the agent jar is not in the staged tree: %v", err)
	}
	if !bytes.Equal(staged, jar) {
		t.Error("the staged jar is not the asset that was served")
	}

	for _, name := range []string{javaAgentFileName, javaAttributesFileName} {
		info, err := os.Stat(filepath.Join(tree.Source, name))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode&0o004 != 0o004 {
			t.Errorf("%s is staged %04o, which the service user a workload runs "+
				"as cannot read", name, mode)
		}
	}

	properties, err := os.ReadFile(filepath.Join(tree.Source, javaAttributesFileName))
	if err != nil {
		t.Fatalf("the properties file is not beside the jar, so the distribution "+
			"would find no package attributes: %v", err)
	}
	for _, want := range []string{
		"dash0.package.name=" + javaPackageName,
		"dash0.package.version=0.1.0-1",
	} {
		if !strings.Contains(string(properties), want) {
			t.Errorf("the properties file does not set %q; it is:\n%s", want, properties)
		}
	}

	dropIn := injectorConfigDir + "/conf.d/java.conf"
	if c, ok := destinations[dropIn]; !ok {
		t.Errorf("no drop-in at %s, so the injector would never load the agent", dropIn)
	} else if c.Type == "config|noreplace" {
		t.Errorf("%s is marked as configuration, so dpkg keeps it through remove "+
			"and the injector goes on naming an agent that is gone", dropIn)
	}

	for _, want := range []string{
		"/usr/share/man/man8/opentelemetry-java.8.gz",
		"/usr/share/doc/" + javaPackageName + "/README.md",
	} {
		if _, ok := destinations[want]; !ok {
			t.Errorf("nothing is installed at %s", want)
		}
	}

	config := javaConfigDir + "/otel-config.yaml"
	if c, ok := destinations[config]; !ok {
		t.Errorf("nothing is installed at %s", config)
	} else if c.Type != "config|noreplace" {
		t.Errorf("%s is staged as %q rather than a conffile, so an upgrade "+
			"replaces whatever an operator edited into it", config, c.Type)
	}
}

// A rollback pin reports one version and ships the jar of the release after
// +really, which is the only tag the fake release server answers.
func TestJavaContentsFetchesTheContentOfARollbackPin(t *testing.T) {
	jar := fakeAgentJar(t)
	cfg := releaseOfPin(t, jar, sha256Hex(jar), sha256Hex(jar), "v99.0.0+really0.1.0")

	contents, cleanup, err := javaContents(cfg)
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	if err != nil {
		t.Fatalf("javaContents: %v", err)
	}

	for _, c := range contents {
		if c.Destination != javaInstallDir {
			continue
		}
		staged, err := os.ReadFile(filepath.Join(c.Source, javaAgentFileName))
		if err != nil {
			t.Fatalf("the agent jar is not in the staged tree: %v", err)
		}
		if !bytes.Equal(staged, jar) {
			t.Error("the staged jar is not the asset of v0.1.0")
		}
		return
	}
	t.Fatalf("nothing is installed at %s", javaInstallDir)
}

func TestJavaContentsRefusesAJarThatDiffersFromThePin(t *testing.T) {
	jar := fakeAgentJar(t)
	cfg := releaseOf(t, append(jar, 0), sha256Hex(jar), sha256Hex(jar))

	_, cleanup, err := javaContents(cfg)
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("want a digest mismatch, got %v", err)
	}
}

// A jar uploaded again under the same tag comes with a digest GitHub computed
// for it, which the pin rejects.
func TestJavaContentsRefusesAReplacedJar(t *testing.T) {
	jar := fakeAgentJar(t)
	cfg := releaseOf(t, jar, sha256Hex(jar), strings.Repeat("00", sha256.Size))

	_, cleanup, err := javaContents(cfg)
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	if err == nil || !strings.Contains(err.Error(), "uploaded again or the tag moved") {
		t.Fatalf("want the pin to reject the jar, got %v", err)
	}
}
