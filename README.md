# Dash0 Linux packages

DEB and RPM packages that instrument every Java, .NET, Node.js, Python and Ruby application on a Linux host with OpenTelemetry and send the telemetry to Dash0.
You install one package and set your Dash0 endpoint and token.
The applications need no code changes and no changes to how they start.

The packages are published at https://packages.dash0.com.
They instrument processes that run directly on the host.
For Kubernetes, use the [Dash0 operator](https://www.dash0.com/docs/dash0/monitoring/kubernetes/dash0-operator/overview).

### Support matrix

| Linux distribution              | Versions               | Notes                                                                                                                                                                                                                                                              |
| ------------------------------- | ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Debian                          | 12 and 13              | Debian 12: the default Ruby is version 3.1 and is not supported.                                                                                                                                                                                                   |
| Ubuntu                          | 22.04, 24.04 and 26.04 | <ul><li>Ubuntu 22.04: the default Ruby is version 3.0 and is not supported.</li><li>Ubuntu 22.04: the default Node.js is version 12 and is not supported.</li><li>Ubuntu 24.04: the default Ruby is version 3.2 and is not supported.</li></ul>                    |
| Fedora                          | 44 and 45              |                                                                                                                                                                                                                                                                    |
| RHEL, Rocky Linux and AlmaLinux | 9 and 10               | <ul><li>Version 9: the default Python is version 3.9 and is not supported. The `python3.11` and `python3.12` packages are supported.</li><li>Version 9: the default Ruby is version 3.0 and is not supported. The `ruby:3.3` module stream is supported.</li></ul> |
| Amazon Linux                    | 2023                   | <ul><li>The default Python is version 3.9 and is not supported. The `python3.11`, `python3.12` and `python3.13` packages are supported.</li><li>The default Ruby is version 3.2 and is not supported. No supported Ruby package is available.</li></ul>            |

All of them on amd64 and arm64.
CI installs the packages on each of these versions and architectures.

The language packages instrument the runtime that the application uses, and that runtime has to meet the versions below.

| Runtime | Versions | Architectures |
| --- | --- | --- |
| .NET | 6 or later | amd64, arm64 |
| Java | 8 or later | any |
| Node.js | 16.0.0 or later | any |
| Python | CPython 3.10 or later | amd64, arm64 |
| Ruby | 3.3 or later | amd64, arm64 |

Each package's README lists the exceptions, such as the Node.js versions that cannot read a configuration file.

## Install

Follow the [installation guide](https://www.dash0.com/docs/dash0/opentelemetry/linux-packages/overview).
Its source is [packaging/common/README.md](packaging/common/README.md).

## Packages

| Package | Contents |
| --- | --- |
| `dash0-opentelemetry` | Nothing of its own. It requires the injector and the keyring and recommends every language package, so apt and dnf install all of them by default. Install this one. |
| `dash0-injector` | The [OpenTelemetry injector](https://github.com/open-telemetry/opentelemetry-injector), which loads the right distribution into each process as it starts. |
| `dash0-keyring` | The key that apt and dnf use to check the packages' signatures. |
| `dash0-dotnet-autoinstrumentation` | The [Dash0 distribution of OpenTelemetry for .NET](https://github.com/dash0hq/opentelemetry-dotnet-distribution). |
| `dash0-java-autoinstrumentation` | The [Dash0 distribution of OpenTelemetry for Java](https://github.com/dash0hq/opentelemetry-java-distribution). |
| `dash0-nodejs-autoinstrumentation` | The [Dash0 distribution of OpenTelemetry for Node.js](https://github.com/dash0hq/opentelemetry-js-distribution). |
| `dash0-python-autoinstrumentation` | The [Dash0 distribution of OpenTelemetry for Python](https://github.com/dash0hq/opentelemetry-python-distribution). |
| `dash0-ruby-autoinstrumentation` | The [Dash0 distribution of OpenTelemetry for Ruby](https://github.com/dash0hq/opentelemetry-ruby-distribution). |

Each package has a README in [packaging/common](packaging/common) with its configuration and known issues.

## How they relate to the upstream OpenTelemetry packages

The [OpenTelemetry packaging project](https://github.com/open-telemetry/opentelemetry-packaging) publishes the same set of packages with the upstream SDKs.
Each Dash0 package replaces its upstream counterpart: installing it removes the upstream package, and the rest of the upstream setup keeps working.
This repository builds the packages with the upstream build code, so the file layout and the package relations are the same as upstream's.

## Contributing

[CONTRIBUTING.md](CONTRIBUTING.md) explains how to build, test and release the packages.

## License

Apache-2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
