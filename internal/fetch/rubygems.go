// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// RegistryRubyGems is the public Ruby gem registry.
const RegistryRubyGems = "https://rubygems.org"

// rubyPlatform is the platform of a gem that ships no compiled code.
const rubyPlatform = "ruby"

// RubyGemsOptions configures a Ruby gem acquisition.
type RubyGemsOptions struct {
	// Lockfile is a Bundler Gemfile.lock. Every gem in its rubygems.org GEM
	// section is installed, in the variant for Arch. PATH sections are skipped:
	// they name local source the caller stages itself.
	Lockfile string
	// Arch is the target architecture, "amd64" or "arm64".
	Arch string
	// Exclude names gems to leave out of the tree.
	Exclude []string
	// DestDir receives the tree, laid out as DestDir/gems/<name>-<version>[-<platform>].
	// It is created if missing.
	DestDir string
	// Client and Registry default to DefaultClient() and RegistryRubyGems.
	Client   *http.Client
	Registry string
}

// Gem is one resolved gem.
type Gem struct {
	Name     string
	Version  string
	Platform string
}

// FullName is the gem's file and directory name.
func (g Gem) FullName() string {
	if g.Platform == rubyPlatform {
		return g.Name + "-" + g.Version
	}
	return g.Name + "-" + g.Version + "-" + g.Platform
}

// RubyGems installs the dependency closure pinned by a Bundler lockfile into
// DestDir for a glibc target architecture, without Ruby on the build host.
//
// The lockfile is the resolution: it pins every gem to an exact version and
// lists the per-platform variant of each gem that ships compiled code. For each
// gem the variant for the target is chosen, downloaded, and checked against the
// digest rubygems.org publishes for that exact file, and against the lockfile's
// CHECKSUMS entry, which every selected gem must have. Only once every file has
// been verified is anything unpacked.
//
// Unpacking extracts each gem's files and nothing else. Nothing is compiled, so
// a gem that has no prebuilt variant for the target and declares a native
// extension fails the build unless it is excluded.
func RubyGems(ctx context.Context, opts RubyGemsOptions) ([]Gem, error) {
	if opts.Lockfile == "" || opts.DestDir == "" {
		return nil, fmt.Errorf("rubygems: Lockfile and DestDir are required")
	}
	client := opts.Client
	if client == nil {
		client = DefaultClient()
	}
	registry := opts.Registry
	if registry == "" {
		registry = RegistryRubyGems
	}

	platforms, err := gnuPlatforms(opts.Arch)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(opts.Lockfile)
	if err != nil {
		return nil, fmt.Errorf("reading lockfile: %w", err)
	}
	lock, err := parseLockfile(string(data))
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", opts.Lockfile, err)
	}

	gems, err := selectGems(lock, platforms, opts.Exclude)
	if err != nil {
		return nil, err
	}

	cache, err := os.MkdirTemp("", "dash0-rubygems-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(cache)

	for _, g := range gems {
		want, err := rubyGemsDigest(ctx, client, registry, g)
		if err != nil {
			return nil, err
		}
		// The lockfile is the one link the registry cannot alter, so a gem it has
		// no checksum for is refused rather than trusted on the registry's word.
		locked, ok := lock.checksums[g.FullName()]
		if !ok {
			return nil, fmt.Errorf("lockfile has no CHECKSUMS entry for %s; regenerate it with Bundler checksums enabled",
				g.FullName())
		}
		if !strings.EqualFold(locked, want) {
			return nil, fmt.Errorf("lockfile checksum for %s is %s, but rubygems.org publishes %s",
				g.FullName(), locked, want)
		}
		path := filepath.Join(cache, g.FullName()+".gem")
		if err := download(ctx, client, registry+"/gems/"+url.PathEscape(g.FullName())+".gem", path); err != nil {
			return nil, err
		}
		if err := VerifySHA256(path, want); err != nil {
			return nil, err
		}
	}

	for _, g := range gems {
		dest := filepath.Join(opts.DestDir, "gems", g.FullName())
		if err := unpackGem(filepath.Join(cache, g.FullName()+".gem"), dest, g.Platform == rubyPlatform); err != nil {
			return nil, fmt.Errorf("unpacking %s: %w", g.FullName(), err)
		}
	}
	return gems, nil
}

// gnuPlatforms returns the gem platforms that run on glibc Linux for an
// architecture, most specific first. Older gems publish the libc-less form.
func gnuPlatforms(arch string) ([]string, error) {
	machine, ok := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[arch]
	if !ok {
		return nil, fmt.Errorf("rubygems: unsupported architecture %q", arch)
	}
	return []string{machine + "-linux-gnu", machine + "-linux"}, nil
}

// lockfile is the part of a Gemfile.lock this package reads.
type lockfile struct {
	// specs maps a gem name to every variant the GEM section lists for it.
	specs map[string][]Gem
	// checksums maps a gem's full name to its hex SHA-256.
	checksums map[string]string
}

// parseLockfile reads the GEM and CHECKSUMS sections of a Gemfile.lock.
//
// Only a GEM section whose remote is rubygems.org is accepted. Any other
// source, such as a GIT section or a second registry, is a gem this package
// cannot verify, so it fails rather than silently leaving the gem out.
func parseLockfile(data string) (*lockfile, error) {
	lock := &lockfile{specs: map[string][]Gem{}, checksums: map[string]string{}}

	var section string
	inSpecs := false
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			section = line
			inSpecs = false
			switch section {
			case "GEM", "PATH", "PLATFORMS", "DEPENDENCIES", "CHECKSUMS", "BUNDLED WITH", "RUBY VERSION":
			default:
				return nil, fmt.Errorf("unsupported lockfile section %q", section)
			}
			continue
		}

		switch section {
		case "GEM":
			if remote, ok := strings.CutPrefix(line, "  remote: "); ok {
				if strings.TrimSuffix(remote, "/") != RegistryRubyGems {
					return nil, fmt.Errorf("unsupported gem source %s", remote)
				}
				continue
			}
			if line == "  specs:" {
				inSpecs = true
				continue
			}
			// Four spaces is a gem; six is one of its dependencies.
			if !inSpecs || !strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "      ") {
				continue
			}
			g, err := parseLockedGem(strings.TrimSpace(line))
			if err != nil {
				return nil, err
			}
			lock.specs[g.Name] = append(lock.specs[g.Name], g)
		case "CHECKSUMS":
			entry, digest, ok := strings.Cut(strings.TrimSpace(line), " sha256=")
			if !ok {
				continue
			}
			g, err := parseLockedGem(entry)
			if err != nil {
				return nil, err
			}
			lock.checksums[g.FullName()] = digest
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(lock.specs) == 0 {
		return nil, fmt.Errorf("no gems in a rubygems.org GEM section")
	}
	return lock, nil
}

// parseLockedGem parses "name (version)" or "name (version-platform)".
func parseLockedGem(entry string) (Gem, error) {
	name, rest, ok := strings.Cut(entry, " (")
	if !ok || !strings.HasSuffix(rest, ")") || name == "" {
		return Gem{}, fmt.Errorf("cannot parse locked gem %q", entry)
	}
	// Versions never contain a hyphen, so the first one starts the platform.
	version, platform, hasPlatform := strings.Cut(strings.TrimSuffix(rest, ")"), "-")
	if version == "" || (hasPlatform && platform == "") {
		return Gem{}, fmt.Errorf("cannot parse locked gem %q", entry)
	}
	if !hasPlatform {
		platform = rubyPlatform
	}
	return Gem{Name: name, Version: version, Platform: platform}, nil
}

// selectGems picks, for every locked gem not excluded, the variant for the
// first matching platform, falling back to the platform-independent one.
func selectGems(lock *lockfile, platforms, exclude []string) ([]Gem, error) {
	names := make([]string, 0, len(lock.specs))
	for name := range lock.specs {
		if !slices.Contains(exclude, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	gems := make([]Gem, 0, len(names))
	for _, name := range names {
		variants := lock.specs[name]
		chosen, found := Gem{}, false
		for _, p := range append(slices.Clone(platforms), rubyPlatform) {
			if i := slices.IndexFunc(variants, func(g Gem) bool { return g.Platform == p }); i >= 0 {
				chosen, found = variants[i], true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("the lockfile has no variant of %s for %s", name, strings.Join(platforms, " or "))
		}
		gems = append(gems, chosen)
	}
	return gems, nil
}

// rubyGemsDigest returns the SHA-256 rubygems.org publishes for one gem file.
func rubyGemsDigest(ctx context.Context, client *http.Client, registry string, g Gem) (string, error) {
	u := fmt.Sprintf("%s/api/v2/rubygems/%s/versions/%s.json?platform=%s",
		registry, url.PathEscape(g.Name), url.PathEscape(g.Version), url.QueryEscape(g.Platform))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching rubygems.org metadata for %s: %w", g.FullName(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching rubygems.org metadata for %s: HTTP %d", g.FullName(), resp.StatusCode)
	}

	var meta struct {
		Version  string `json:"version"`
		Platform string `json:"platform"`
		SHA      string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", fmt.Errorf("decoding rubygems.org metadata for %s: %w", g.FullName(), err)
	}

	// A digest that is valid, but for another version or platform, is the
	// mistake this guards against.
	if meta.Version != g.Version || meta.Platform != g.Platform {
		return "", fmt.Errorf("rubygems.org metadata for %s describes %s-%s", g.FullName(), meta.Version, meta.Platform)
	}
	if meta.SHA == "" {
		return "", fmt.Errorf("rubygems.org publishes no sha256 for %s", g.FullName())
	}
	return meta.SHA, nil
}

// unpackGem extracts a gem's files into dest. A .gem is an uncompressed tar
// holding metadata.gz (the gemspec as YAML) and data.tar.gz (the files).
//
// With checkExtensions, a gem whose gemspec declares a native extension is
// rejected: its compiled code would have to be built on the target.
func unpackGem(gemPath, dest string, checkExtensions bool) error {
	f, err := os.Open(gemPath)
	if err != nil {
		return err
	}
	defer f.Close()

	extracted := false
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		switch hdr.Name {
		case "metadata.gz":
			if !checkExtensions {
				continue
			}
			exts, err := gemspecExtensions(tr)
			if err != nil {
				return err
			}
			if len(exts) > 0 {
				return fmt.Errorf("it declares native extensions (%s) and has no prebuilt variant for the target; "+
					"exclude it or pin a version that ships one", strings.Join(exts, ", "))
			}
		case "data.tar.gz":
			if err := extractTarGz(tr, dest); err != nil {
				return err
			}
			extracted = true
		}
	}
	if !extracted {
		return fmt.Errorf("no data.tar.gz in the gem")
	}
	return nil
}

// gemspecExtensions returns the extensions a gzipped YAML gemspec declares.
//
// The gemspec is not parsed as YAML: the field is a top-level sequence of
// plain strings, written either as "extensions: []" or as "- path" lines after
// the key, and that is all this needs to recognise.
func gemspecExtensions(r io.Reader) ([]string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	var exts []string
	inExtensions := false
	scanner := bufio.NewScanner(gz)
	for scanner.Scan() {
		line := scanner.Text()
		if inExtensions {
			if item, ok := strings.CutPrefix(line, "- "); ok {
				exts = append(exts, strings.Trim(strings.TrimSpace(item), `"'`))
				continue
			}
			break
		}
		if rest, ok := strings.CutPrefix(line, "extensions:"); ok {
			if strings.TrimSpace(rest) != "" {
				// An inline list; anything but [] declares extensions.
				if strings.TrimSpace(rest) != "[]" {
					exts = append(exts, strings.TrimSpace(rest))
				}
				break
			}
			inExtensions = true
		}
	}
	return exts, scanner.Err()
}

// extractTarGz extracts regular files and directories into dest, refusing any
// entry that would land outside it and any link, which a gem has no need for.
func extractTarGz(r io.Reader, dest string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("entry %q escapes the gem directory", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				return err
			}
			// Normalise modes: keep only whether the file is executable.
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("entry %q has unsupported type %q", hdr.Name, hdr.Typeflag)
		}
	}
}
