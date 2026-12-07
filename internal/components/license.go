// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

// withLicense returns comp with the license text shipped where each format's
// policy expects it. Debian wants a copyright file in the doc directory, which
// minimized images keep when they drop the rest of /usr/share/doc, so NOTICE
// goes inside it rather than beside it. Fedora wants LICENSE and NOTICE marked
// %license under /usr/share/licenses, which rpm keeps even on a host installed
// with --nodocs.
func withLicense(comp builder.Component) builder.Component {
	return decorateContents(comp, func(cfg builder.Config, contents files.Contents) (files.Contents, func(), error) {
		staging, err := os.MkdirTemp("", "dash0-license-*")
		if err != nil {
			return nil, nil, err
		}
		cleanup := func() { os.RemoveAll(staging) }

		copyright := filepath.Join(staging, "copyright")
		if err := writeCopyright(cfg, comp.Name, copyright); err != nil {
			return nil, cleanup, fmt.Errorf("%s: %w", comp.Name, err)
		}
		return append(contents, licenseFiles(cfg, comp.PackageName, copyright)...), cleanup, nil
	})
}

// licenseFiles returns the license entries for one package, with copyright
// the path of its rendered copyright file.
func licenseFiles(cfg builder.Config, packageName, copyright string) files.Contents {
	licenseDir := "/usr/share/licenses/" + packageName
	return files.Contents{
		forPackager("deb", builder.RegularFile(copyright, "/usr/share/doc/"+packageName+"/copyright", 0o644)),
		forPackager("rpm", licenseFile(licensePath(cfg), licenseDir+"/LICENSE")),
		forPackager("rpm", licenseFile(noticePath(cfg), licenseDir+"/NOTICE")),
	}
}

// writeCopyright renders the deb copyright file for a component: the
// statement shared by every package, the component's own paragraph about the
// software it bundles, then NOTICE.
func writeCopyright(cfg builder.Config, component, dst string) error {
	var parts [][]byte
	for _, src := range copyrightSources(cfg, component) {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		parts = append(parts, bytes.TrimRight(data, "\n"))
	}
	separator := []byte(strings.Repeat("-", 80))
	out := bytes.Join([][]byte{parts[0], parts[1], separator, parts[2]}, []byte("\n\n"))
	return os.WriteFile(dst, append(out, '\n'), 0o644)
}

// copyrightSources returns the files writeCopyright joins, in order.
func copyrightSources(cfg builder.Config, component string) []string {
	return []string{
		filepath.Join(cfg.PackagingDir, "common", "copyright"),
		filepath.Join(commonDir(cfg, component), "copyright"),
		noticePath(cfg),
	}
}

// licensePath returns the LICENSE at the repository root, beside the
// packaging directory.
func licensePath(cfg builder.Config) string {
	return filepath.Join(filepath.Dir(cfg.PackagingDir), "LICENSE")
}

// noticePath returns cfg.NoticeFile, or the NOTICE beside the packaging
// directory when it is unset, which is how the builder resolves it.
func noticePath(cfg builder.Config) string {
	if cfg.NoticeFile != "" {
		return cfg.NoticeFile
	}
	return filepath.Join(filepath.Dir(cfg.PackagingDir), "NOTICE")
}

// licenseFile returns an entry rpm marks %license.
func licenseFile(src, dst string) *files.Content {
	c := builder.RegularFile(src, dst, 0o644)
	c.Type = files.TypeRPMLicense
	return c
}

// forPackager restricts c to one format; nfpm drops it from the other.
func forPackager(packager string, c *files.Content) *files.Content {
	c.Packager = packager
	return c
}
