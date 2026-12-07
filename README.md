# dash0-packages

DEB and RPM packages for the Dash0 distributions of the OpenTelemetry SDKs,
built to plug into the OpenTelemetry injector.

## What this is

The [OpenTelemetry Packaging SIG][packaging] ships auto-instrumentation as OS
packages, and designed the package graph so a vendor can substitute its own
distribution: every dependency edge points at a *virtual* package name carrying
an interface generation suffix, such as
`opentelemetry-nodejs-autoinstrumentation1`. A package that provides that name
satisfies the contract, whoever built it.

This repository builds those substitutes. `dash0-nodejs-autoinstrumentation`
provides `opentelemetry-nodejs-autoinstrumentation1`, and conflicts with and
replaces the upstream `opentelemetry-nodejs-autoinstrumentation`, so installing
it removes upstream's in the same transaction and the injector keeps working
unchanged.

The packaging rules themselves are not reimplemented here: the upstream
`packaging/builder` is consumed as a Go library, so layout, relations and the
nfpm invocation stay upstream's. What this repository supplies is which
distribution to fetch, what to stage, and the Dash0 package identity.

[packaging]: https://github.com/open-telemetry/opentelemetry-packaging

## Status

| Package | Provides | Status |
| --- | --- | --- |
| `dash0-injector` | `opentelemetry-injector1` | Builds; see [the RPM swap limitation](#known-limitation-replacing-upstreams-injector-on-rpm) |
| `dash0-dotnet-autoinstrumentation` | `opentelemetry-dotnet-autoinstrumentation1` | Builds, end-to-end green |
| `dash0-java-autoinstrumentation` | `opentelemetry-java-autoinstrumentation1` | Builds, end-to-end green |
| `dash0-nodejs-autoinstrumentation` | `opentelemetry-nodejs-autoinstrumentation1` | Builds, end-to-end green |
| `dash0-python-autoinstrumentation` | `opentelemetry-python-autoinstrumentation1` | Builds, end-to-end green |
| `dash0-ruby-autoinstrumentation` | `opentelemetry-ruby-autoinstrumentation1` | Builds, end-to-end green |
| `dash0-keyring` | nothing; it replaces no upstream package | Builds; installs the Dash0 signing certificate where apt and rpm each read one |
| `dash0-opentelemetry` | nothing; it replaces no upstream package | Builds, end-to-end green; Depends on `dash0-injector` and Recommends every language package |

The packages are signed and published at https://packages.dash0.com.
[packaging/common/README.md](packaging/common/README.md) describes how to
install and configure them, and is published on https://www.dash0.com/docs.

To build, test or version the packages, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Why the .NET package configures a minimum runtime version

Before attaching the CoreCLR profiler, the injector reads the application's
`.runtimeconfig.json` and skips any process whose target framework is older
than a configured minimum major version, because attaching a profiler the
application's runtime cannot load is worse than attaching none. **The
injector's default is 8.**

The Dash0 .NET distribution supports .NET 6 and later — it ships managed
assemblies for net6.0 through net10.0 — so
`packaging/common/dotnet/injector.conf` sets:

```sh
dotnet_auto_instrumentation_minimum_dotnet_major_version=6
```

Without that line every .NET 6 and .NET 7 process on the host runs
uninstrumented, and the only sign is a line at info level. Two tests hold it in
place: `make validate` asserts the drop-in carries the setting, and the
end-to-end workload targets net6.0, so it is instrumented only while the
setting is there.

## Why there is a Dash0 injector

The injector applies `/etc/opentelemetry/injector/default_env.conf` to the
processes it instruments, but only variables whose names carry an allowed
prefix — a list fixed when the library is compiled. Upstream's build allows
`OTEL_` alone, and the Dash0 distributions read `DASH0_`-prefixed settings, so
with upstream's injector there is no way to configure them.

`dash0-injector` is upstream's injector from a pinned commit, built with
`-Dallowed-env-var-prefixes=OTEL_,DASH0_`. Nothing else differs, so every
`conf.d` drop-in and every piece of upstream documentation still applies. It is
compiled rather than repackaged from a release asset because the prefix list is
a compile-time constant.

### Known limitation: replacing upstream's injector on RPM

Installing `dash0-injector` over an already-installed `opentelemetry-injector`
on an RPM system leaves `/etc/ld.so.preload` without an injector entry, so
nothing is instrumented even though the transaction succeeded. rpm runs the
incoming package's `%post` before erasing the one it obsoletes, and upstream's
`%preun` — which cannot distinguish removal from replacement — strips the entry
again. Remove `opentelemetry-injector` first, or repair with `dnf reinstall
dash0-injector`. DEB is unaffected, because dpkg removes before it configures.

An RPM `%posttrans` hook fixes this, and this package deliberately does not
carry one: it would exist in one format only, and there is no installed base of
upstream injectors to swap away from. `packaging/common/injector/README.md` has
the full account; the decision is revisited if that stops being true.

## License

Apache-2.0; see [LICENSE](LICENSE) and [NOTICE](NOTICE). A deb ships a
plain-text `/usr/share/doc/<package>/copyright`. It points at the Apache-2.0
text Debian provides in `/usr/share/common-licenses`, says what the package
bundles and where that software's license files are, and includes `NOTICE`. An
rpm ships `LICENSE` and `NOTICE` instead, marked `%license`, under
`/usr/share/licenses/<package>/`.
