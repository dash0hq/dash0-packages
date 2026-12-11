# Dash0 Linux packages

Install the `dash0-opentelemetry` system package, and every Java, .NET, Node.js, Python and Ruby application on a Linux host sends its telemetry to Dash0.
You don't change the applications' code, their start commands or their service definitions, and there is no agent to wire into each service.

The packages put the OpenTelemetry injector and the Dash0 distributions of the OpenTelemetry SDKs on the host.
From then on, the injector instruments every process that starts, with the distribution for its runtime.
They come as DEB and RPM packages for Debian, Ubuntu, Fedora, RHEL and Amazon Linux 2023.

The packages instrument processes that run directly on the host, not in containers.
On Kubernetes, use the [Dash0 operator](https://www.dash0.com/docs/dash0/monitoring/kubernetes/dash0-operator/overview) instead.

## Getting started

### 1. Add the Dash0 repository and install the packages

The commands below need `curl`, and `sudo` or a root shell.
Install `curl` first if the host does not have it.

On a Debian or Ubuntu host:

```sh
sudo curl -fsSL https://packages.dash0.com/dash0-archive-keyring.pgp \
  -o /usr/share/keyrings/dash0-archive-keyring.pgp
sudo tee /etc/apt/sources.list.d/dash0.sources > /dev/null <<'EOF'
Types: deb
URIs: https://packages.dash0.com/apt
Suites: stable
Components: main
Signed-By: /usr/share/keyrings/dash0-archive-keyring.pgp
EOF
sudo apt-get update && sudo apt-get install dash0-opentelemetry
```

On a Fedora, RHEL or Amazon Linux 2023 host:

```sh
sudo mkdir -p /etc/pki/rpm-gpg
sudo curl -fsSL https://packages.dash0.com/dash0.asc \
  -o /etc/pki/rpm-gpg/RPM-GPG-KEY-dash0
sudo tee /etc/yum.repos.d/dash0.repo > /dev/null <<'EOF'
[dash0]
name=Dash0
baseurl=https://packages.dash0.com/rpm/packages
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///etc/pki/rpm-gpg/RPM-GPG-KEY-dash0
EOF
sudo dnf install dash0-opentelemetry
```

> [!NOTE]
> On an RPM host that already has the upstream `opentelemetry-injector`, replacing it with `dash0-injector` in one transaction leaves nothing instrumented until the injector package is reinstalled.
> See [the RPM limitation](injector/README.md#limitation-replacing-upstreams-injector-on-rpm) for how to avoid it.

### 2. Configure where telemetry goes

Set the Dash0 endpoint and your auth token in `/etc/opentelemetry/injector/default_env.conf`:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=<OTLP via HTTP endpoint>
OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20<auth token>,Dash0-Dataset=<dataset>
```

> [!NOTE]
> The [Linux packages integration in Dash0](https://app.dash0.com/hub/integration/int_dash0_linux_packages/overview#setup) shows this file with your endpoint, auth token and dataset filled in.

Write the space in `Bearer <token>` as `%20`.
The injector applies this file to every process it instruments, so restart the processes for the settings to take effect.
A variable set in this file replaces the value a process sets itself, for example in its systemd unit, so set only what applies to every process on the host here.
The [Injector](injector/README.md#configuration) page and each language page describe the settings in detail.

## How the packages fit together

| Package | Page | What it contains |
| --- | --- | --- |
| `dash0-opentelemetry` | [Metapackage](opentelemetry/README.md) | Pulls in the injector, the keyring and every language package |
| `dash0-injector` | [Injector](injector/README.md) | The OpenTelemetry injector, built to pass `DASH0_` environment variables through to the processes it instruments |
| `dash0-dotnet-autoinstrumentation` | [.NET](dotnet/README.md) | The [Dash0 distribution of the OpenTelemetry .NET SDK and automatic instrumentations](https://www.dash0.com/docs/dash0/opentelemetry/distributions/dotnet/overview) |
| `dash0-java-autoinstrumentation` | [Java](java/README.md) | The [Dash0 distribution of the OpenTelemetry Java agent](https://www.dash0.com/docs/dash0/opentelemetry/distributions/java/overview) |
| `dash0-nodejs-autoinstrumentation` | [Node.js](nodejs/README.md) | The [Dash0 distribution of the OpenTelemetry Node.js SDK and automatic instrumentations](https://www.dash0.com/docs/dash0/opentelemetry/distributions/nodejs/overview) |
| `dash0-python-autoinstrumentation` | [Python](python/README.md) | The [Dash0 distribution of the OpenTelemetry Python SDK and automatic instrumentations](https://www.dash0.com/docs/dash0/opentelemetry/distributions/python/overview) |
| `dash0-ruby-autoinstrumentation` | [Ruby](ruby/README.md) | The [Dash0 distribution of the OpenTelemetry Ruby SDK and automatic instrumentations](https://www.dash0.com/docs/dash0/opentelemetry/distributions/ruby/overview) |
| `dash0-keyring` | [Keyring](keyring/README.md) | The Dash0 signing certificate and the repository definitions for apt and dnf |

![dash0-opentelemetry depends on dash0-injector and dash0-keyring, and recommends the .NET, Java, Node.js, Python and Ruby automatic instrumentation packages](../../assets/package-relations.svg)

## Installing only automatic instrumentations for selected languages

`dash0-opentelemetry` recommends all language packages, so `apt` and `dnf` install all of them by default.
To install the support for only some languages, skip the recommended packages and list the languages you want explicitly.

On a Debian or Ubuntu host:

```sh
sudo apt-get install --no-install-recommends dash0-opentelemetry dash0-java-autoinstrumentation
```

On a Fedora, RHEL or Amazon Linux 2023 host:

```sh
sudo dnf install --setopt=install_weak_deps=False dash0-opentelemetry dash0-java-autoinstrumentation
```


## Configuration

Each language package ships an [OpenTelemetry declarative configuration](https://opentelemetry.io/docs/languages/sdk-configuration/declarative-configuration/) file at `/etc/opentelemetry/<language>/otel-config.yaml`.
When `OTEL_CONFIG_FILE` is unset or empty, the distribution reads this file, so it configures every instrumented process by default.
The file takes the endpoint, the auth token and the other common settings from the `OTEL_` variables in `default_env.conf`, so most hosts never edit it.
Each language page describes what its file contains, and which settings it keeps or replaces.

### Setting `OTEL_CONFIG_FILE`

To use a file of your own for one application, set `OTEL_CONFIG_FILE` to its path in the systemd unit or the wrapper that starts that application.
Do not set it in `default_env.conf`.
The injector applies that file to every process it instruments, whatever its language, so every distribution on the host then reads the same file instead of its own.
A file names resource detectors that only one SDK knows, and the other SDKs fail in different ways:

- A Java process does not start its agent, runs uninstrumented and exits zero.
- A Node.js or Python process prints one warning on stderr and exports nothing.
- A Ruby process logs `Config: unknown resource detector`, keeps exporting, and loses its Dash0 detectors, so its telemetry arrives under `unknown_service`.
- A .NET process logs `Ignoring unknown resource detector` in its agent log, keeps exporting, and loses the detectors the file does not name.

### Propagators

Every shipped file declares `tracecontext`, `baggage` and `xray` under `propagator`, in that order, which is what the distributions use without a configuration file.
A configuration file never reads `OTEL_PROPAGATORS`, so to turn off X-Ray propagation, remove `xray` from the file's `propagator` list.

The order matters.
The composite propagator extracts in order, and the last propagator that finds a valid context wins.
With `xray` last, a request carrying both a `traceparent` and an `X-Amzn-Trace-Id` with a `Parent` continues the X-Ray trace.
An `X-Amzn-Trace-Id` without a `Parent`, which an AWS load balancer adds to a request that arrived without one, is rejected by the X-Ray extractor, and the `traceparent` context is kept.
On the way out, every propagator injects, so outgoing requests carry both headers.

### Upgrades, removal and the upstream packages' files

The files are conffiles, so the package manager keeps an edited copy:

- **Upgrade:** an edited file stays in place.
  When a new version also changes the shipped file, `dpkg` asks which one to keep, and `rpm` writes the new one to `otel-config.yaml.rpmnew`.
- **Removal on an RPM host:** an edited file is renamed to `otel-config.yaml.rpmsave`.
  Installing the package again writes the shipped file and does not restore `otel-config.yaml.rpmsave`.
- **Removal on a DEB host:** an edited file stays in place, and installing the package again keeps it.

The upstream OpenTelemetry packages for Java, .NET, Node.js and Python ship a file at the same path, which their SDKs read only when `OTEL_CONFIG_FILE` names it.
There is no upstream Ruby package.
When a Dash0 package replaces an upstream one, an unedited upstream file is replaced by the Dash0 one.
An edited upstream file stays in place, and the Dash0 file is written beside it:

| | Where the Dash0 file goes |
| --- | --- |
| `dpkg` | `otel-config.yaml.dpkg-dist`, or wherever you choose at the conffile prompt, which defaults to keeping the old file |
| `rpm` | `otel-config.yaml.rpmnew`, with one `warning:` line in the output |

The `dpkg` prompt is dpkg's own, not debconf's, so `DEBIAN_FRONTEND=noninteractive` does not answer it, and an unattended `apt-get install` fails with `end of file on stdin at conffile prompt`.
Pass `-o Dpkg::Options::=--force-confold` to keep the edited file, or `-o Dpkg::Options::=--force-confnew` to take the Dash0 one, which leaves the edited file at `otel-config.yaml.dpkg-old`.

The distribution reads whichever file ends up at the path on the next process start, so merge your edits straight away.
Look in `/etc/opentelemetry/<language>/` for `otel-config.yaml.dpkg-dist`, `otel-config.yaml.dpkg-old` or `otel-config.yaml.rpmnew`, and merge your edits into the Dash0 file.
Switching back to an upstream package disposes of the files in the same way, with the roles reversed.

## Features by language

The tables show what each language package does with its shipped `otel-config.yaml` in effect and no `OTEL_CONFIG_FILE` set.
Some features come from that file, and others from the Dash0 distribution or the upstream SDK, so editing the file does not turn every row off.
Each language page says which settings its file keeps or replaces.

In the tables, ✓ means yes, — means no, and ? means not verified yet.

### Trace sampling

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Default sampler | `parent_based(always_on)` | `always_on` ¹ | `parent_based(always_on)` | `always_on` ² | `parent_based(always_on)` |
| Records spans when the incoming parent is not sampled | — | ✓ | — | ✓ | — |

- ¹ Java, Default sampler: The distribution also writes `always_on` into a configuration file that names no sampler, so removing it from the file changes nothing.
- ² Python, Default sampler: Only the file sets it, so a file that names no sampler gets `parent_based(always_on)`.

### Propagation

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| W3C `tracecontext` and `baggage` | ✓ | ✓ | ✓ | ✓ | ✓ |
| AWS X-Ray (`xray`) | ✓ | ✓ | ✓ | ✓ | ✓ |

### Resource attributes

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Host (`host.*`) | ✓ | ✓ | ✓ | — ¹ | — ² |
| Process (`process.*`) | ✓ | ✓ | ✓ | — ³ | ✓ ⁴ |
| Container (`container.id`) | ✓ | ✓ | — ⁵ | — | ✓ |
| Kubernetes pod (`k8s.pod.uid`) | — | — | ✓ | ✓ | ✓ |
| `service.name` when none is set | Entry assembly name | Spring application name, jar manifest `Implementation-Title`, or jar file name ⁶ | `name` in the nearest `package.json` | Installed package, `pyproject.toml` or script name | Rails or Rack application, or script name |
| Distribution (`telemetry.distro.*`) | ✓ | ✓ | ✓ | ✓ | ✓ |
| Package (`dash0.package.*`) | ✓ | ✓ | ✓ | ✓ | ✓ |

- ¹ Python, Host (`host.*`): The Python distribution does not add host attributes without a configuration file either, so the file leaves the detector out to keep the resource the same; add `host` to the file to get them.
- ² Ruby, Host (`host.*`): The Ruby SDK has no host detector.
- ³ Python, Process (`process.*`): The Python distribution does not add process attributes without a configuration file either, so the file leaves the detector out to keep the resource the same; add `process` to the file to get them.
- ⁴ Ruby, Process (`process.*`): The Ruby SDK adds process attributes to every resource, so there is no detector to list.
- ⁵ Node.js, Container (`container.id`): The Node.js SDK cannot build its container detector from a configuration file.
- ⁶ Java, `service.name` when none is set: The first of these that is set wins, from the `spring`, `manifest` and `jar` detectors the file lists; a `java -cp` launch with no Spring application name gets `unknown_service:java`.

### Export

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Traces, metrics and logs over OTLP/HTTP | ✓ | ✓ | ✓ | ✓ | ✓ |
| `OTEL_METRIC_EXPORT_INTERVAL` and `OTEL_METRIC_EXPORT_TIMEOUT` | ✓ | ✓ ¹ | ✓ | ✓ | — |

- ¹ Java, `OTEL_METRIC_EXPORT_INTERVAL` and `OTEL_METRIC_EXPORT_TIMEOUT`: Write them in milliseconds, without a unit; a value such as `30s` makes the agent reject the whole file, and the JVM then runs without instrumentation.

### Control

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Reads `/etc/opentelemetry/<language>/otel-config.yaml` without `OTEL_CONFIG_FILE` | ✓ ¹ | ✓ | ✓ ² | ✓ | ✓ |
| `DASH0_DISABLE=true` turns instrumentation off | ✓ | ✓ | ✓ | ✓ | ✓ |
| `DASH0_AUTOMATIC_SERVICE_NAME=false` turns the derived `service.name` off | — ³ | — | ✓ | ✓ | ✓ |

- ¹ .NET, Reads `/etc/opentelemetry/<language>/otel-config.yaml` without `OTEL_CONFIG_FILE`: Unless `OTEL_EXPERIMENTAL_FILE_BASED_CONFIGURATION_ENABLED` is set to anything other than `true`.
- ² Node.js, Reads `/etc/opentelemetry/<language>/otel-config.yaml` without `OTEL_CONFIG_FILE`: On Node.js 18.19.0 or later, except 20.0.0 to 20.5.1; older versions ignore the file and configure themselves from the environment, so the tables do not apply to them.
- ³ .NET, `DASH0_AUTOMATIC_SERVICE_NAME=false` turns the derived `service.name` off: The SDK's own fallback still names the service after the entry assembly, so the flag only drops `service.version`.
