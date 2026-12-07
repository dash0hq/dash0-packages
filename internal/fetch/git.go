// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// commitSHA matches a full 40-character hexadecimal commit id.
var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// GitOptions configures a source checkout.
type GitOptions struct {
	// Repo is the clone URL.
	Repo string
	// Ref is a tag, a branch, a fully qualified ref such as refs/tags/v1.2.3,
	// or a full 40-character commit id.
	//
	// Prefer a tag. A tag is what a project publishes as a release, it reads as
	// a version to anyone looking at the pin, and it moves rarely enough that a
	// moved one is a signal rather than noise. A branch builds whatever it
	// points at today, so two builds of the same source tree can differ.
	Ref string
	// DestDir receives the working tree. It is created if missing.
	DestDir string
}

// Git checks out one revision of a repository, shallowly, and returns the
// commit id it ended up at.
//
// A ref is resolved to a commit id before fetching, and the checkout is
// verified to be at that id afterwards. So whatever the ref named at the
// moment it was read is what gets built, and a tag that moves mid-build fails
// the verification instead of silently changing the package. The returned id
// is the exact source that went in, worth recording wherever the build is.
func Git(ctx context.Context, opts GitOptions) (string, error) {
	if opts.Repo == "" || opts.DestDir == "" {
		return "", fmt.Errorf("git: Repo and DestDir are required")
	}
	if opts.Ref == "" {
		return "", fmt.Errorf("git: Ref is required")
	}

	commit, fetchSpec, err := resolve(ctx, opts.Repo, opts.Ref)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(opts.DestDir, 0o755); err != nil {
		return "", err
	}

	steps := [][]string{
		{"init", "--quiet"},
		{"remote", "add", "origin", opts.Repo},
		{"fetch", "--quiet", "--depth", "1", "origin", fetchSpec},
		{"checkout", "--quiet", "FETCH_HEAD"},
	}
	for _, args := range steps {
		if err := git(ctx, opts.DestDir, args...); err != nil {
			return "", err
		}
	}

	head, err := gitOutput(ctx, opts.DestDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if head != commit {
		return "", fmt.Errorf("git: %s resolved to %s but the checkout is at %s; "+
			"the ref moved during the build", opts.Ref, commit, head)
	}
	return head, nil
}

// resolve turns a ref into the commit id it names, and the refspec to fetch.
//
// A commit id is fetched directly. Anything else is resolved with ls-remote
// and then fetched by its own name rather than by the resolved id, because
// fetching an arbitrary commit id needs a server setting not every host
// enables — the verification after checkout is what makes that safe.
func resolve(ctx context.Context, repo, ref string) (commit, fetchSpec string, err error) {
	if commitSHA.MatchString(ref) {
		return ref, ref, nil
	}
	// An uppercase or abbreviated id is a likely typo for a full one, and would
	// otherwise be looked up as a branch name and reported as simply missing.
	if looksLikeCommitID(ref) {
		return "", "", fmt.Errorf("git: %q looks like a commit id but is not 40 lowercase hex characters; "+
			"use the full id, or a tag", ref)
	}

	candidates := refCandidates(ref)
	refs, err := lsRemote(ctx, repo, candidates...)
	if err != nil {
		return "", "", err
	}

	// Tags win over branches, and an annotated tag's peeled commit wins over
	// the tag object itself — checking out a tag object would land on the
	// annotation, not the code.
	for _, candidate := range candidates {
		if sha, ok := refs[candidate]; ok {
			return sha, strings.TrimSuffix(candidate, "^{}"), nil
		}
	}
	return "", "", fmt.Errorf("git: %s has no ref %q (looked for %s)",
		repo, ref, strings.Join(candidates, ", "))
}

// refCandidates lists the refs a name could mean, in resolution order.
func refCandidates(ref string) []string {
	if strings.HasPrefix(ref, "refs/") {
		// Fully qualified: only the peel is worth trying in addition.
		return []string{ref + "^{}", ref}
	}
	return []string{
		"refs/tags/" + ref + "^{}",
		"refs/tags/" + ref,
		"refs/heads/" + ref,
	}
}

// lsRemote returns the commit id for each of the given refs that exists.
func lsRemote(ctx context.Context, repo string, refs ...string) (map[string]string, error) {
	args := append([]string{"ls-remote", repo}, refs...)
	cmd := exec.CommandContext(ctx, "git", args...)
	// Never prompt: a private or mistyped URL must fail rather than hang a
	// build waiting on credentials nobody is there to type.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-remote %s: %w", repo, err)
	}

	found := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		sha, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !commitSHA.MatchString(sha) {
			continue
		}
		found[name] = sha
	}
	return found, nil
}

// looksLikeCommitID reports whether a ref is probably a mistyped commit id:
// hex-ish and long enough that no one would name a tag that.
func looksLikeCommitID(ref string) bool {
	if len(ref) < 7 {
		return false
	}
	for _, r := range ref {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func git(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), out, err)
	}
	return nil
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
