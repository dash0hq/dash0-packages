// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Package components describes the Dash0 auto-instrumentation packages.
//
// The packages are built with open-telemetry/opentelemetry-packaging's
// packaging/builder, which owns the layout rules, the nfpm invocation and the
// relation model. This package supplies only what is Dash0-specific: which
// distribution to fetch, what to stage, and how the package identifies itself.
//
// Each package is a vendor replacement in the sense of the upstream design doc
// (docs/design/packages-meta-architecture.md): it provides the interface
// generation virtual name, and conflicts with and replaces the concrete
// upstream package it stands in for.
package components

import (
	"fmt"

	"github.com/open-telemetry/opentelemetry-packaging/packaging/builder"
)

// Installation paths. These are the upstream paths, deliberately: the injector
// resolves agents there, and a replacement package owns the files of the
// package it replaces.
const (
	installDir = "/usr/lib/opentelemetry"
	configDir  = "/etc/opentelemetry"

	injectorConfigDir  = configDir + "/injector"
	injectorInstallDir = installDir + "/injector"
	dotnetInstallDir   = installDir + "/dotnet"
	dotnetConfigDir    = configDir + "/dotnet"
	javaConfigDir      = configDir + "/java"
	javaInstallDir     = installDir + "/java"
	nodejsInstallDir   = installDir + "/nodejs"
	nodejsConfigDir    = configDir + "/nodejs"
	pythonConfigDir    = configDir + "/python"
	pythonInstallDir   = installDir + "/python"
	rubyInstallDir     = installDir + "/ruby"
	rubyConfigDir      = configDir + "/ruby"
)

// Package identity applied to every Dash0 package.
const (
	vendor     = "Dash0"
	maintainer = "Dash0 Inc. <support@dash0.com>"
	license    = "Apache-2.0"
	homepage   = "https://github.com/dash0hq/dash0-packages"
)

// All lists every buildable component, each shipping its license (see
// withLicense) and owning the parents of its payload, license files included
// (see ownParents). The injector comes first: it ships the conf.d directory
// the language packages drop into, and they own it alongside it.
var All = decorateAll([]builder.Component{
	Injector,
	Dotnet,
	Java,
	Nodejs,
	Python,
	Ruby,
	Keyring,
	Metapackage,
}, withLicense, ownParents)

// ByName returns the component with the given name.
func ByName(name string) (builder.Component, bool) {
	for _, c := range All {
		if c.Name == name {
			return c, true
		}
	}
	return builder.Component{}, false
}

// Arches lists the architectures the build supports. A component that fetches
// a per-architecture asset needs a pin for each.
var Arches = []string{"amd64", "arm64"}

// Names returns every component name, for command-line help.
func Names() []string {
	names := make([]string, 0, len(All))
	for _, c := range All {
		names = append(names, c.Name)
	}
	return names
}

// ApplyIdentity stamps the Dash0 package identity onto a Config. It leaves the
// caller's Version, Arch, PackagingDir and OutputDir alone.
func ApplyIdentity(cfg builder.Config) builder.Config {
	cfg.Vendor = vendor
	cfg.Maintainer = maintainer
	cfg.License = license
	cfg.Homepage = homepage
	return cfg
}

// displaces builds the relation set for a package that stands in for the named
// upstream package. The virtual name carries the interface generation; the
// concrete name is what gets displaced.
//
// nfpm renders Replaces as DEB Replaces and RPM Obsoletes. The RPM spelling
// has a visible consequence: with both repositories enabled, installing the
// upstream name redirects here unless the client passes --setopt=obsoletes=0.
func displaces(concrete string) builder.Relations {
	return builder.Relations{
		Provides:  []string{concrete + "1"},
		Conflicts: []string{concrete},
		Replaces:  []string{concrete},
	}
}

// dependsOnKeyring returns rel with a hard dependency on the keyring package
// added. Every Dash0 package carries it, so that a host which fetched the
// signing certificate by hand to bootstrap the repository ends up owning it
// through a package instead. An unowned keyring is never upgraded, so a
// rotated certificate would never reach that host and it would be left
// rejecting the repository it installed from.
func dependsOnKeyring(rel builder.Relations) builder.Relations {
	rel.Depends = append(rel.Depends, keyringPackageName)
	return rel
}

// replaces builds the relation set for a package that stands in for an
// upstream language agent package.
func replaces(language string) builder.Relations {
	concrete := fmt.Sprintf("opentelemetry-%s-autoinstrumentation", language)
	rel := dependsOnKeyring(displaces(concrete))
	// Suggests, not Depends: the agent is usable without the injector, and
	// dash0-opentelemetry pulls the injector in for the standard case.
	rel.Suggests = []string{"opentelemetry-injector1"}
	return rel
}
