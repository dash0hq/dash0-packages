// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package fetch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo is a local git repository standing in for an upstream one.
type repo struct {
	url    string
	dir    string
	first  string // commit id of the first commit
	second string // commit id of the second commit, and the tip of main
	t      *testing.T
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %s: %v", strings.Join(args, " "), out, err)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) commit(name string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(name+"\n"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", ".")
	r.git("commit", "--quiet", "-m", name)
	return r.git("rev-parse", "HEAD")
}

// newRepo builds a repository with two commits on main. The first commit
// carries a lightweight tag v1.0.0 and an annotated tag v2.0.0, and a branch
// "stable" also points at it — so the tip and the tags are distinguishable.
func newRepo(t *testing.T) *repo {
	t.Helper()

	r := &repo{dir: t.TempDir(), t: t}
	r.url = "file://" + r.dir

	r.git("init", "--quiet", "-b", "main")
	r.first = r.commit("first")

	r.git("tag", "v1.0.0")
	r.git("tag", "-a", "v2.0.0", "-m", "release 2")
	r.git("branch", "stable")

	r.second = r.commit("second")
	return r
}

// checkedOut reports which files the checkout contains.
func checkedOut(t *testing.T, dir, name string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func TestGitResolvesEveryKindOfRef(t *testing.T) {
	r := newRepo(t)

	cases := []struct {
		name string
		ref  string
		want string
	}{
		{name: "lightweight tag", ref: "v1.0.0", want: r.first},
		{name: "annotated tag", ref: "v2.0.0", want: r.first},
		{name: "fully qualified tag", ref: "refs/tags/v1.0.0", want: r.first},
		{name: "branch", ref: "stable", want: r.first},
		{name: "default branch", ref: "main", want: r.second},
		{name: "fully qualified branch", ref: "refs/heads/main", want: r.second},
		{name: "commit id", ref: r.first, want: r.first},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "src")
			got, err := Git(t.Context(), GitOptions{Repo: r.url, Ref: tc.ref, DestDir: dest})
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("resolved to %s, want %s", got, tc.want)
			}

			// An annotated tag must land on the commit, not the tag object.
			if !checkedOut(t, dest, "first") {
				t.Error("checkout is missing the first commit's file")
			}
			wantSecond := tc.want == r.second
			if checkedOut(t, dest, "second") != wantSecond {
				t.Errorf("second file present = %v, want %v", !wantSecond, wantSecond)
			}
		})
	}
}

// TestGitPrefersTagsOverBranches pins the documented precedence: when a tag and
// a branch share a name, the tag wins, because a tag is what we ask people to
// pin and silently preferring the branch would build something else.
func TestGitPrefersTagsOverBranches(t *testing.T) {
	r := newRepo(t)
	// "release" names the first commit as a tag and the tip as a branch.
	r.git("tag", "release", r.first)
	r.git("branch", "release", r.second)

	dest := filepath.Join(t.TempDir(), "src")
	got, err := Git(t.Context(), GitOptions{Repo: r.url, Ref: "release", DestDir: dest})
	if err != nil {
		t.Fatal(err)
	}
	if got != r.first {
		t.Fatalf("resolved to %s (the branch), want %s (the tag)", got, r.first)
	}
}

func TestGitRejectsUnknownRefs(t *testing.T) {
	r := newRepo(t)

	for _, ref := range []string{"v9.9.9", "nonexistent-branch", "refs/tags/absent"} {
		dest := filepath.Join(t.TempDir(), "src")
		_, err := Git(t.Context(), GitOptions{Repo: r.url, Ref: ref, DestDir: dest})
		if err == nil {
			t.Errorf("want reject for %q, got accept", ref)
			continue
		}
		if !strings.Contains(err.Error(), ref) {
			t.Errorf("error for %q should name the ref, got %v", ref, err)
		}
	}
}

// TestGitRejectsPartialCommitIDs keeps a mistyped id from being looked up as a
// branch name and reported as merely missing.
func TestGitRejectsPartialCommitIDs(t *testing.T) {
	r := newRepo(t)

	for _, ref := range []string{r.first[:12], strings.ToUpper(r.first)} {
		dest := filepath.Join(t.TempDir(), "src")
		_, err := Git(t.Context(), GitOptions{Repo: r.url, Ref: ref, DestDir: dest})
		if err == nil {
			t.Errorf("want reject for %q, got accept", ref)
			continue
		}
		if !strings.Contains(err.Error(), "full id") {
			t.Errorf("error for %q should suggest the full id, got %v", ref, err)
		}
	}
}

// TestGitAcceptsHexishTagNames guards the mistyped-id check against false
// positives: short hex-looking names are legitimate tags.
func TestGitAcceptsHexishTagNames(t *testing.T) {
	r := newRepo(t)
	r.git("tag", "abcdef", r.first)

	dest := filepath.Join(t.TempDir(), "src")
	got, err := Git(t.Context(), GitOptions{Repo: r.url, Ref: "abcdef", DestDir: dest})
	if err != nil {
		t.Fatal(err)
	}
	if got != r.first {
		t.Fatalf("resolved to %s, want %s", got, r.first)
	}
}

func TestGitRequiresRepoRefAndDest(t *testing.T) {
	r := newRepo(t)

	for _, opts := range []GitOptions{
		{Ref: "v1.0.0", DestDir: t.TempDir()},
		{Repo: r.url, DestDir: t.TempDir()},
		{Repo: r.url, Ref: "v1.0.0"},
	} {
		if _, err := Git(t.Context(), opts); err == nil {
			t.Errorf("want reject for %+v, got accept", opts)
		}
	}
}

func TestRefCandidatesOrder(t *testing.T) {
	// The peeled annotated tag has to come first, or an annotated tag resolves
	// to the tag object rather than the commit it points at.
	got := refCandidates("v1.0.0")
	want := []string{"refs/tags/v1.0.0^{}", "refs/tags/v1.0.0", "refs/heads/v1.0.0"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}

	got = refCandidates("refs/heads/main")
	want = []string{"refs/heads/main^{}", "refs/heads/main"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
}
