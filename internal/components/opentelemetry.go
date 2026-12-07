// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

package components

import (
	"path/filepath"

	"github.com/goreleaser/nfpm/v2/files"
	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

const (
	opentelemetryName        = "opentelemetry"
	opentelemetryPackageName = "dash0-opentelemetry"
)

// Metapackage is the dash0-opentelemetry package, the one name a host installs
// to get the injector and every Dash0 language package.
//
// It Depends on the injector, without which no language package instruments
// anything, and Recommends the language packages, so a host can remove one it
// does not run without removing this package. A host that skips weak
// dependencies gets the injector alone and has to install languages by name.
//
// The relations name the concrete Dash0 packages rather than the upstream
// virtual names, so they never resolve to an upstream provider. It has no
// relation to upstream's opentelemetry package, so only the Dash0 repository
// is needed.
var Metapackage = builder.Component{
	Name:        opentelemetryName,
	PackageName: opentelemetryPackageName,
	Description: "Dash0 OpenTelemetry automatic instrumentation for Linux hosts",
	Noarch:      true,
	Relations: dependsOnKeyring(builder.Relations{
		Depends: []string{injectorPackageName},
		Recommends: []string{
			dotnetPackageName,
			javaPackageName,
			nodejsPackageName,
			pythonPackageName,
			rubyPackageName,
		},
	}),
	ContentsFunc: opentelemetryContents,
}

func opentelemetryContents(cfg builder.Config) (files.Contents, func(), error) {
	return files.Contents{
		builder.RegularFile(filepath.Join(commonDir(cfg, opentelemetryName), "README.md"),
			"/usr/share/doc/"+opentelemetryPackageName+"/README.md", 0o644),
	}, func() {}, nil
}
