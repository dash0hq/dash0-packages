// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package pkginspect

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
)

// A .deb is an ar archive of three members: debian-binary, a control tarball
// and a data tarball. Reading it here rather than shelling to dpkg-deb keeps
// validation runnable on any machine, including the macOS laptops this is
// developed on, where dpkg-deb does not exist.

// DebContents is a .deb opened for payload inspection as well as metadata.
type DebContents struct {
	*Package
	files map[string][]byte
}

// OpenDeb reads a .deb including its payload, so a test can assert what is
// inside an installed file and not only that the path exists.
func OpenDeb(name string) (*DebContents, error) {
	members, err := readAr(name)
	if err != nil {
		return nil, err
	}

	control, err := readTarMember(members, "control.tar")
	if err != nil {
		return nil, fmt.Errorf("%s: control: %w", name, err)
	}
	data, err := readTarMember(members, "data.tar")
	if err != nil {
		return nil, fmt.Errorf("%s: data: %w", name, err)
	}

	pkg := &Package{Format: "deb", Path: name,
		Modes: map[string]fs.FileMode{}, DirModes: map[string]fs.FileMode{}}
	if err := pkg.applyControl(string(control["./control"].body)); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	for line := range strings.SplitSeq(string(control["./conffiles"].body), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			pkg.ConfigFiles = append(pkg.ConfigFiles, line)
		}
	}

	payload := make(map[string][]byte, len(data))
	for entry, content := range data {
		// Tar entries are relative ("./usr/lib/..."); installed paths are
		// absolute, which is how every other layer of this repo names them.
		absolute := path.Clean("/" + strings.TrimPrefix(entry, "./"))
		if content.dir {
			pkg.DirModes[absolute] = content.mode
			continue
		}
		pkg.Files = append(pkg.Files, absolute)
		if content.symlink {
			pkg.Symlinks = append(pkg.Symlinks, absolute)
		} else {
			pkg.Modes[absolute] = content.mode
		}
		payload[absolute] = content.body
	}
	slices.Sort(pkg.Files)

	return &DebContents{Package: pkg, files: payload}, nil
}

func openDeb(name string) (*Package, error) {
	deb, err := OpenDeb(name)
	if err != nil {
		return nil, err
	}
	return deb.Package, nil
}

// ReadFile returns the contents of an installed file.
func (d *DebContents) ReadFile(name string) ([]byte, error) {
	content, ok := d.files[name]
	if !ok {
		return nil, fmt.Errorf("%s does not install %s", d.Path, name)
	}
	return content, nil
}

// applyControl parses a Debian control stanza. Continuation lines start with
// whitespace and belong to the previous field.
func (p *Package) applyControl(control string) error {
	if strings.TrimSpace(control) == "" {
		return fmt.Errorf("no control file")
	}

	fields := map[string]string{}
	var current string
	for line := range strings.SplitSeq(control, "\n") {
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			fields[current] += " " + strings.TrimSpace(line)
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		current = strings.TrimSpace(name)
		fields[current] = strings.TrimSpace(value)
	}

	p.Name = fields["Package"]
	p.Arch = fields["Architecture"]
	p.Maintainer = fields["Maintainer"]
	p.Homepage = fields["Homepage"]
	p.Provides = splitList(fields["Provides"])
	p.Conflicts = splitList(fields["Conflicts"])
	p.Replaces = splitList(fields["Replaces"])
	p.Recommends = splitList(fields["Recommends"])
	p.Suggests = splitList(fields["Suggests"])
	p.Depends = splitList(fields["Depends"])

	// DEB carries one version string; split it the way dpkg does, on the last
	// hyphen, so assertions can be shared with RPM.
	version := fields["Version"]
	if i := strings.LastIndex(version, "-"); i >= 0 {
		p.Version, p.Release = version[:i], version[i+1:]
	} else {
		p.Version = version
	}

	if p.Name == "" {
		return fmt.Errorf("control file has no Package field")
	}
	return nil
}

func splitList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var out []string
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// readAr returns every member of an ar archive.
func readAr(name string) (map[string][]byte, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(data, []byte(magic)) {
		return nil, fmt.Errorf("%s is not an ar archive", name)
	}

	members := map[string][]byte{}
	for offset := len(magic); offset+60 <= len(data); {
		header := data[offset : offset+60]
		memberName := strings.TrimRight(strings.TrimSpace(string(header[0:16])), "/")
		size, err := strconv.Atoi(strings.TrimSpace(string(header[48:58])))
		if err != nil {
			return nil, fmt.Errorf("%s: bad member size for %q: %w", name, memberName, err)
		}
		start := offset + 60
		if start+size > len(data) {
			return nil, fmt.Errorf("%s: member %q runs past end of file", name, memberName)
		}
		members[memberName] = data[start : start+size]
		// Members are padded to an even offset.
		offset = start + size + size%2
	}
	return members, nil
}

type tarEntry struct {
	body    []byte
	mode    fs.FileMode
	symlink bool
	dir     bool
}

// readTarMember finds the member whose name starts with prefix and returns
// every entry in it, keyed by entry name.
func readTarMember(members map[string][]byte, prefix string) (map[string]tarEntry, error) {
	entries := map[string]tarEntry{}
	err := walkTarMember(members, prefix, func(header *tar.Header, body io.Reader) (bool, error) {
		content, err := io.ReadAll(body)
		if err != nil {
			return false, err
		}
		entries[header.Name] = tarEntry{
			body:    content,
			mode:    fs.FileMode(header.Mode).Perm(),
			symlink: header.Typeflag == tar.TypeSymlink,
			dir:     header.Typeflag == tar.TypeDir,
		}
		return false, nil
	})
	return entries, err
}

// ReadDebFile returns the contents of one installed file. It decompresses the
// payload only as far as that file and keeps nothing else, so reading a small
// file from a large package does not hold the whole payload in memory.
func ReadDebFile(name, file string) ([]byte, error) {
	members, err := readAr(name)
	if err != nil {
		return nil, err
	}
	var content []byte
	err = walkTarMember(members, "data.tar", func(header *tar.Header, body io.Reader) (bool, error) {
		if header.Typeflag != tar.TypeReg || path.Clean("/"+strings.TrimPrefix(header.Name, "./")) != file {
			return false, nil
		}
		content, err = io.ReadAll(body)
		return true, err
	})
	if err != nil {
		return nil, fmt.Errorf("%s: data: %w", name, err)
	}
	if content == nil {
		return nil, fmt.Errorf("%s does not install %s", name, file)
	}
	return content, nil
}

// walkTarMember finds the member whose name starts with prefix and calls visit
// for each entry in it, stopping early once visit reports it is done.
func walkTarMember(members map[string][]byte, prefix string, visit func(*tar.Header, io.Reader) (bool, error)) error {
	for name, content := range members {
		if !strings.HasPrefix(name, prefix) {
			continue
		}

		var reader io.Reader = bytes.NewReader(content)
		switch {
		case strings.HasSuffix(name, ".gz"):
			gz, err := gzip.NewReader(reader)
			if err != nil {
				return err
			}
			defer gz.Close()
			reader = gz
		case name == prefix:
			// Uncompressed, nothing to wrap.
		default:
			// zstd and xz would need a dependency; nfpm defaults to gzip and
			// this repo does not override it, so an unexpected compression is
			// a change worth failing on rather than silently skipping.
			return fmt.Errorf("unsupported compression for member %q", name)
		}

		tr := tar.NewReader(bufio.NewReader(reader))
		for {
			header, err := tr.Next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			switch header.Typeflag {
			case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
			default:
				return fmt.Errorf("unsupported tar entry type %q for %s",
					header.Typeflag, header.Name)
			}
			done, err := visit(header, tr)
			if err != nil || done {
				return err
			}
		}
	}
	return fmt.Errorf("no %s member", prefix)
}
