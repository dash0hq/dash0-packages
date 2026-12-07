// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package pkginspect

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path"
)

// An RPM is a 96-byte lead, a signature header and a metadata header, each
// header being an index of tagged entries followed by a data store. Only the
// headers are read here: every declaration validation cares about lives in
// them, including the file list, so the compressed cpio payload never has to
// be decoded.
//
// Reading it here rather than shelling to rpm is what lets the same assertions
// run on a developer's macOS laptop and on a CI runner, with no difference in
// coverage between the two and nothing that silently skips.

const (
	rpmTagName    = 1000
	rpmTagVersion = 1001
	rpmTagRelease = 1002
	rpmTagVendor  = 1011
	rpmTagLicense = 1014
	rpmTagURL     = 1020
	rpmTagArch    = 1022

	rpmTagFileModes  = 1030
	rpmTagFileDigest = 1035
	rpmTagFileFlags  = 1037
	rpmTagPackager   = 1015
	rpmTagProvides   = 1047
	rpmTagConflicts  = 1054
	rpmTagObsoletes  = 1090
	rpmTagRecommends = 5046
	rpmTagSuggests   = 5049
	rpmTagRequires   = 1049
	rpmTagDirIndexes = 1116
	rpmTagBasenames  = 1117
	rpmTagDirnames   = 1118

	rpmTagFileDigestAlgo = 5011
)

// rpmDigestSHA256 is PGPHASHALGO_SHA256, the file digest algorithm nfpm and
// rpmbuild write.
const rpmDigestSHA256 = 8

// rpmFileConfig is the RPMFILE_CONFIG bit in the file flags, and
// rpmFileNoReplace is RPMFILE_NOREPLACE. Preserving an operator's edits across
// an upgrade takes both: with the config bit alone rpm installs the packaged
// version over the edited one and moves the edits aside to .rpmsave, and only
// the noreplace bit makes it leave the edited file alone and write the
// packaged version beside it as .rpmnew.
const (
	rpmFileConfig    = 1 << 0
	rpmFileNoReplace = 1 << 4
)

// rpmFileLicense is RPMFILE_LICENSE, the %license marker.
const rpmFileLicense = 1 << 7

// The file-type bits of a POSIX mode, spelled out rather than taken from
// syscall: these describe bytes inside an RPM built for another platform, not
// anything on the machine running the check.
const (
	syscallIFMT  = 0xf000
	syscallIFDIR = 0x4000
	syscallIFLNK = 0xa000
)

type rpmEntry struct {
	tag    int32
	typ    int32
	offset int32
	count  int32
}

type rpmHeader struct {
	entries map[int32]rpmEntry
	store   []byte
}

func openRPM(name string) (*Package, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}

	if len(data) < 96 || !bytes.Equal(data[:4], []byte{0xed, 0xab, 0xee, 0xdb}) {
		return nil, fmt.Errorf("%s is not an RPM", name)
	}

	// The signature header is padded to an 8-byte boundary; the metadata
	// header that follows it is not.
	offset := 96
	_, next, err := readRPMHeader(data, offset)
	if err != nil {
		return nil, fmt.Errorf("%s: signature header: %w", name, err)
	}
	offset = next + (8-next%8)%8

	header, _, err := readRPMHeader(data, offset)
	if err != nil {
		return nil, fmt.Errorf("%s: metadata header: %w", name, err)
	}

	pkg := &Package{
		Format:     "rpm",
		Path:       name,
		Name:       header.string(rpmTagName),
		Version:    header.string(rpmTagVersion),
		Release:    header.string(rpmTagRelease),
		Arch:       header.string(rpmTagArch),
		Vendor:     header.string(rpmTagVendor),
		License:    header.string(rpmTagLicense),
		Homepage:   header.string(rpmTagURL),
		Maintainer: header.string(rpmTagPackager),
		Provides:   header.strings(rpmTagProvides),
		Conflicts:  header.strings(rpmTagConflicts),
		Replaces:   header.strings(rpmTagObsoletes),
		Recommends: header.strings(rpmTagRecommends),
		Suggests:   header.strings(rpmTagSuggests),
		Depends:    header.strings(rpmTagRequires),
		Modes:      map[string]fs.FileMode{},
		DirModes:   map[string]fs.FileMode{},
	}
	if pkg.Name == "" {
		return nil, fmt.Errorf("%s: header has no name", name)
	}

	// The file list is stored split: a directory table, a basename per file,
	// and an index from each basename into the directory table.
	dirs := header.strings(rpmTagDirnames)
	bases := header.strings(rpmTagBasenames)
	indexes := header.int32s(rpmTagDirIndexes)
	flags := header.int32s(rpmTagFileFlags)
	modes := header.uint16s(rpmTagFileModes)
	// Digests of another algorithm are left out rather than mislabeled, so a
	// test comparing one fails on the missing digest.
	var digests []string
	if algo := header.int32s(rpmTagFileDigestAlgo); len(algo) > 0 && algo[0] == rpmDigestSHA256 {
		digests = header.strings(rpmTagFileDigest)
		pkg.SHA256 = map[string]string{}
	}

	for i, base := range bases {
		if i >= len(indexes) || int(indexes[i]) >= len(dirs) {
			return nil, fmt.Errorf("%s: file %q has no directory entry", name, base)
		}
		// rpm lists the directories it owns alongside the files in them, where
		// a deb's data tarball carries only the files. Dropping them keeps
		// Files meaning the same thing in both formats, so an assertion
		// written once holds for both.
		if i < len(modes) && modes[i]&syscallIFMT == syscallIFDIR {
			pkg.DirModes[path.Clean(dirs[indexes[i]]+base)] = fs.FileMode(modes[i]).Perm()
			continue
		}
		full := path.Clean(dirs[indexes[i]] + base)
		pkg.Files = append(pkg.Files, full)
		if i < len(modes) {
			if modes[i]&syscallIFMT == syscallIFLNK {
				pkg.Symlinks = append(pkg.Symlinks, full)
			} else {
				pkg.Modes[full] = fs.FileMode(modes[i]).Perm()
			}
		}
		if i < len(flags) && flags[i]&(rpmFileConfig|rpmFileNoReplace) == rpmFileConfig|rpmFileNoReplace {
			pkg.ConfigFiles = append(pkg.ConfigFiles, full)
		}
		if i < len(digests) && digests[i] != "" {
			pkg.SHA256[full] = digests[i]
		}
		if i < len(flags) && flags[i]&rpmFileLicense != 0 {
			pkg.LicenseFiles = append(pkg.LicenseFiles, full)
		}
	}

	return pkg, nil
}

// readRPMHeader parses one header and returns the offset just past it.
func readRPMHeader(data []byte, offset int) (*rpmHeader, int, error) {
	if offset+16 > len(data) {
		return nil, 0, fmt.Errorf("truncated before header")
	}
	if !bytes.Equal(data[offset:offset+3], []byte{0x8e, 0xad, 0xe8}) {
		return nil, 0, fmt.Errorf("bad header magic at offset %d", offset)
	}

	count := int(binary.BigEndian.Uint32(data[offset+8 : offset+12]))
	storeSize := int(binary.BigEndian.Uint32(data[offset+12 : offset+16]))
	indexStart := offset + 16
	storeStart := indexStart + count*16
	storeEnd := storeStart + storeSize
	if count < 0 || storeSize < 0 || storeEnd > len(data) {
		return nil, 0, fmt.Errorf("header at offset %d runs past end of file", offset)
	}

	header := &rpmHeader{entries: make(map[int32]rpmEntry, count), store: data[storeStart:storeEnd]}
	for i := range count {
		raw := data[indexStart+i*16 : indexStart+(i+1)*16]
		entry := rpmEntry{
			tag:    int32(binary.BigEndian.Uint32(raw[0:4])),
			typ:    int32(binary.BigEndian.Uint32(raw[4:8])),
			offset: int32(binary.BigEndian.Uint32(raw[8:12])),
			count:  int32(binary.BigEndian.Uint32(raw[12:16])),
		}
		header.entries[entry.tag] = entry
	}
	return header, storeEnd, nil
}

// string returns a single-string tag, empty when absent.
func (h *rpmHeader) string(tag int32) string {
	values := h.strings(tag)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// strings returns a string or string-array tag as a slice.
func (h *rpmHeader) strings(tag int32) []string {
	entry, ok := h.entries[tag]
	if !ok {
		return nil
	}
	// 6 = STRING, 8 = STRING_ARRAY, 9 = I18NSTRING. All are NUL-terminated
	// strings laid end to end in the store.
	if entry.typ != 6 && entry.typ != 8 && entry.typ != 9 {
		return nil
	}
	if entry.offset < 0 || int(entry.offset) > len(h.store) {
		return nil
	}

	rest := h.store[entry.offset:]
	out := make([]string, 0, entry.count)
	for range entry.count {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			break
		}
		out = append(out, string(rest[:end]))
		rest = rest[end+1:]
	}
	return out
}

// int32s returns an INT32 array tag.
func (h *rpmHeader) int32s(tag int32) []int32 {
	entry, ok := h.entries[tag]
	if !ok || entry.typ != 4 {
		return nil
	}
	end := int(entry.offset) + int(entry.count)*4
	if entry.offset < 0 || end > len(h.store) {
		return nil
	}

	out := make([]int32, 0, entry.count)
	for i := range int(entry.count) {
		at := int(entry.offset) + i*4
		out = append(out, int32(binary.BigEndian.Uint32(h.store[at:at+4])))
	}
	return out
}

// uint16s returns an INT16 array tag. File modes are stored there, and the
// file-type bits sit above the int16 sign bit, so they are read unsigned.
func (h *rpmHeader) uint16s(tag int32) []uint16 {
	entry, ok := h.entries[tag]
	if !ok || entry.typ != 3 {
		return nil
	}
	end := int(entry.offset) + int(entry.count)*2
	if entry.offset < 0 || end > len(h.store) {
		return nil
	}

	out := make([]uint16, 0, entry.count)
	for i := range int(entry.count) {
		at := int(entry.offset) + i*2
		out = append(out, binary.BigEndian.Uint16(h.store[at:at+2]))
	}
	return out
}
