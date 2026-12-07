// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-github/v93/github"
)

// APIGitHub is the GitHub REST API.
const APIGitHub = "https://api.github.com"

// GitHubReleaseOptions configures a release asset acquisition.
type GitHubReleaseOptions struct {
	// Owner and Repo name the repository, for example "dash0hq" and
	// "opentelemetry-java-distribution".
	Owner string
	Repo  string
	// Tag is the exact release tag. A moving name such as "latest" is not
	// accepted.
	Tag string
	// Asset is the exact asset file name within that release.
	Asset string
	// SHA256 is the hex digest committed for the asset, and it is required.
	// A "sha256:" prefix is accepted. The download must match it whatever
	// GitHub reports.
	SHA256 string
	// DestFile is the path the asset is written to. Its parent is created if
	// missing, and an existing file is replaced.
	DestFile string
	// Mode is the permission mode DestFile ends up with, and it is required.
	Mode os.FileMode
	// Token authenticates the API and the download.
	Token string
	// Client and API default to DefaultClient() and APIGitHub.
	Client *http.Client
	API    string
}

// GitHubRelease downloads one release asset and verifies it against the
// committed SHA256.
//
// The digest GitHub computed at upload arrives in the same API response as the
// download URL, so on its own it catches only transport corruption: an asset
// uploaded again, or a tag moved, comes with a matching digest. It is still
// compared with the pin before downloading, because a difference there names
// the cause in the error rather than leaving a bare checksum mismatch.
func GitHubRelease(ctx context.Context, opts GitHubReleaseOptions) error {
	if opts.Owner == "" || opts.Repo == "" || opts.Tag == "" || opts.Asset == "" ||
		opts.SHA256 == "" || opts.DestFile == "" || opts.Mode == 0 {
		return fmt.Errorf("github release: Owner, Repo, Tag, Asset, SHA256, DestFile and Mode are required")
	}
	// Normalised once, so the comparison with GitHub's digest and the check of
	// the download accept the same forms.
	pinned := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(opts.SHA256), "sha256:"))
	if !sha256Hex.MatchString(pinned) {
		return fmt.Errorf("github release: SHA256 %q is not a hex SHA-256", opts.SHA256)
	}
	client := opts.Client
	if client == nil {
		client = DefaultClient()
	}
	api := opts.API
	if api == "" {
		api = APIGitHub
	}

	clientOptions := []github.ClientOptionsFunc{
		github.WithHTTPClient(client),
		github.WithURLs(&api, nil),
	}
	if opts.Token != "" {
		clientOptions = append(clientOptions, github.WithAuthToken(opts.Token))
	}
	gh, err := github.NewClient(clientOptions...)
	if err != nil {
		return fmt.Errorf("github release: %w", err)
	}

	release, _, err := gh.Repositories.GetReleaseByTag(ctx, opts.Owner, opts.Repo, opts.Tag)
	if err != nil {
		hint := ""
		var apiErr *github.ErrorResponse
		if errors.As(err, &apiErr) && apiErr.Response != nil &&
			apiErr.Response.StatusCode == http.StatusNotFound && opts.Token == "" {
			hint = " (a private repository also reports 404 without a token; " +
				"set GITHUB_TOKEN)"
		}
		return fmt.Errorf("fetching release %s of %s/%s: %w%s",
			opts.Tag, opts.Owner, opts.Repo, err, hint)
	}

	if release.GetTagName() != opts.Tag {
		return fmt.Errorf("asked %s/%s for %s and got %q",
			opts.Owner, opts.Repo, opts.Tag, release.GetTagName())
	}
	if release.GetDraft() {
		return fmt.Errorf("%s of %s/%s is still a draft",
			opts.Tag, opts.Owner, opts.Repo)
	}

	var asset *github.ReleaseAsset
	for _, candidate := range release.Assets {
		if candidate.GetName() == opts.Asset {
			asset = candidate
			break
		}
	}
	if asset == nil {
		names := make([]string, 0, len(release.Assets))
		for _, candidate := range release.Assets {
			names = append(names, candidate.GetName())
		}
		return fmt.Errorf("%s of %s/%s has no asset %q; it has %s",
			opts.Tag, opts.Owner, opts.Repo, opts.Asset, strings.Join(names, ", "))
	}
	if reported, ok := strings.CutPrefix(asset.GetDigest(), "sha256:"); ok && !strings.EqualFold(reported, pinned) {
		return fmt.Errorf(
			"GitHub reports sha256 %s for %s in %s/%s %s, but %s is pinned: "+
				"the asset was uploaded again or the tag moved since it was pinned",
			reported, opts.Asset, opts.Owner, opts.Repo, opts.Tag, pinned)
	}

	if err := os.MkdirAll(filepath.Dir(opts.DestFile), 0o755); err != nil {
		return err
	}

	partial, err := os.CreateTemp(filepath.Dir(opts.DestFile), filepath.Base(opts.DestFile)+".*.part")
	if err != nil {
		return err
	}
	defer os.Remove(partial.Name())
	defer partial.Close()

	body, _, err := gh.Repositories.DownloadReleaseAsset(
		ctx, opts.Owner, opts.Repo, asset.GetID(), client)
	if err != nil {
		return fmt.Errorf("downloading %s of %s/%s %s: %w",
			opts.Asset, opts.Owner, opts.Repo, opts.Tag, err)
	}
	defer body.Close()

	if _, err := io.Copy(partial, body); err != nil {
		return fmt.Errorf("writing %s: %w", partial.Name(), err)
	}
	if err := partial.Close(); err != nil {
		return err
	}

	if err := verifySHA256As(partial.Name(), opts.DestFile, pinned); err != nil {
		return fmt.Errorf("%s of %s/%s %s: %w", opts.Asset, opts.Owner, opts.Repo, opts.Tag, err)
	}
	if err := os.Chmod(partial.Name(), opts.Mode); err != nil {
		return err
	}
	return os.Rename(partial.Name(), opts.DestFile)
}

func GitHubToken() string {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			return token
		}
	}
	return ""
}
