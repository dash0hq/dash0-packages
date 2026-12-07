# dash0-opentelemetry

The package to install to instrument a Linux host with Dash0.
It installs no software of its own, only its documentation and license, and pulls in the other Dash0 packages.

## Dependencies

| Package | Relation | Why |
| --- | --- | --- |
| [`dash0-injector`](../injector/README.md) | Depends | Without the injector no language package instruments anything |
| [`dash0-keyring`](../keyring/README.md) | Depends | Every Dash0 package depends on it, so the signing certificate is owned by a package that upgrades it |
| [`dash0-dotnet-autoinstrumentation`](../dotnet/README.md) | Recommends | .NET |
| [`dash0-java-autoinstrumentation`](../java/README.md) | Recommends | Java |
| [`dash0-nodejs-autoinstrumentation`](../nodejs/README.md) | Recommends | Node.js |
| [`dash0-python-autoinstrumentation`](../python/README.md) | Recommends | Python |
| [`dash0-ruby-autoinstrumentation`](../ruby/README.md) | Recommends | Ruby |

The relations name the Dash0 packages, so they never resolve to an upstream package.
This package has no relation to upstream's `opentelemetry` package, and needs only the Dash0 repository.

## Installed files

| Path | Purpose |
| --- | --- |
| `/usr/share/doc/dash0-opentelemetry/README.md` | The installed copy of this page |
| `/usr/share/doc/dash0-opentelemetry/copyright` | The license statement and the notice, DEB only |
| `/usr/share/licenses/dash0-opentelemetry/LICENSE` | The license, RPM only |
| `/usr/share/licenses/dash0-opentelemetry/NOTICE` | The notice, RPM only |

## Versioning

Every language package takes its version from the distribution inside it.
This one bundles no distribution, so its version is a plain integer, raised by hand when the set of packages it pulls in changes.
The packaging revision after the hyphen counts packages built from one version.
