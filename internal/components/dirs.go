// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"fmt"
	"maps"
	"os"
	"path"
	"slices"

	"github.com/goreleaser/fileglob"
	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

// distributionDirs are the directories the base system already provides on
// every supported distribution. A package installs into them but never claims
// them, so removing it never takes away a directory something else relies on.
//
// /usr/share/man/man8 is missing on purpose: filesystem owns it on Fedora and
// RHEL but not on Amazon Linux 2023, so the packages that ship a man page own
// it too. rpm keeps a directory until its last owner goes, so sharing it with
// filesystem is harmless.
//
// tests/validate keeps its own copy of this list; change both together.
var distributionDirs = []string{
	"/",
	"/etc",
	"/etc/pki",
	"/etc/pki/rpm-gpg",
	"/etc/yum.repos.d",
	"/usr",
	"/usr/lib",
	"/usr/share",
	"/usr/share/doc",
	"/usr/share/licenses",
	"/usr/share/man",
}

// ownParents returns comp with a directory entry for every parent of its
// payload outside distributionDirs. nfpm writes every parent into a deb but
// only explicit directory entries into an rpm, so without these rpm removes
// the files and leaves their directories on disk, owned by nothing.
func ownParents(comp builder.Component) builder.Component {
	return decorateContents(comp, func(_ builder.Config, contents files.Contents) (files.Contents, func(), error) {
		if err := checkSingleFiles(contents); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", comp.Name, err)
		}
		return withParents(contents), nil, nil
	})
}

// checkSingleFiles rejects a file or config entry that nfpm would expand into
// several files: a glob source, or a directory source. nfpm creates the
// directories such an entry needs as implicit directories, which an rpm does
// not list, and withParents walks only the destination it is given, so it
// cannot declare them either. builder.Tree has neither problem: nfpm lists
// every directory of a tree explicitly.
func checkSingleFiles(contents files.Contents) error {
	for _, c := range contents {
		switch c.Type {
		case "", files.TypeFile, files.TypeConfig, files.TypeConfigNoReplace, files.TypeConfigMissingOK:
		default:
			continue
		}
		if fileglob.ContainsMatchers(c.Source) {
			return fmt.Errorf("%s is a glob; use builder.Tree so the rpm owns the directories it creates", c.Source)
		}
		if info, err := os.Stat(c.Source); err == nil && info.IsDir() {
			return fmt.Errorf("%s is a directory; use builder.Tree so the rpm owns the directories it creates", c.Source)
		}
	}
	return nil
}

// formats are the packagers this repository builds. An entry whose Packager
// names one of them reaches only that format, and an empty Packager reaches
// both.
var formats = []string{"deb", "rpm"}

// withParents appends a directory entry for each undeclared parent of
// contents, stopping at the first parent the distribution provides.
// Destinations are made absolute as nfpm installs them, so a relative one
// cannot claim /usr or /usr/lib.
//
// Parents are worked out per format, so a directory only one format's entries
// need reaches only that format, and a directory declared for one format still
// gets declared for the other.
func withParents(contents files.Contents) files.Contents {
	distribution := make(map[string]bool, len(distributionDirs))
	for _, d := range distributionDirs {
		distribution[d] = true
	}

	needed := map[string][]string{}
	for _, format := range formats {
		declared := map[string]bool{}
		for _, c := range contents {
			if reaches(c, format) {
				declared[files.NormalizeAbsoluteFilePath(c.Destination)] = true
			}
		}
		for _, c := range contents {
			if !reaches(c, format) {
				continue
			}
			for dir := path.Dir(files.NormalizeAbsoluteFilePath(c.Destination)); !declared[dir] && !distribution[dir]; dir = path.Dir(dir) {
				declared[dir] = true
				needed[dir] = append(needed[dir], format)
			}
		}
	}

	for _, dir := range slices.Sorted(maps.Keys(needed)) {
		entry := builder.Directory(dir)
		if len(needed[dir]) == 1 {
			entry.Packager = needed[dir][0]
		}
		contents = append(contents, entry)
	}
	return contents
}

// reaches reports whether nfpm puts c into a package of the given format.
func reaches(c *files.Content, format string) bool {
	return c.Packager == "" || c.Packager == format
}
