# Contributing to dash0-packages

How to build, test and version the packages in this repository. The user
documentation is in [packaging/common/README.md](packaging/common/README.md)
and the README of each package, which are published on
https://www.dash0.com/docs.

## Building

Requires Go, `npm`, `git` and `tar` on PATH, plus network access. The Zig
compiler the injector needs is downloaded and digest-checked automatically into
`build/toolchains/`; nothing else has to be installed. No Docker is needed to
build packages, only to test installing them.

```sh
make packages                      # every component, deb and rpm, amd64
make packages COMPONENT=nodejs FORMAT=deb ARCH=arm64
make test
```

Artifacts land in `build/packages/`.

## Testing

Three layers, cheapest first.

```sh
make lint          # gofmt and go vet
make test          # unit tests; no container, no network
make packages      # build everything into build/packages
make validate      # assert against the built packages
make e2e           # install into real base images, assert on real telemetry
```

`make validate` reads the finished `.deb` and `.rpm` back with
`internal/pkginspect` — pure Go, no `dpkg-deb` or `rpm` needed — and checks
package identity, the vendor relations, the payload layout, and that both
formats carry exactly the same file list. It restates what each package should
be rather than deriving it from `internal/components`, so a change of intent is
caught and not just a change of implementation.

`make e2e` installs the packages through `apt` and `dnf` from a local
repository, lets the injector activate them, and drives an application that
imports nothing from OpenTelemetry. Every assertion is made at an OTLP sink
running on the host, so a suite can only pass if the whole path works. The
container plumbing is upstream's `testutil` and `testutil/otelsink`, imported
rather than copied: a package that replaces an upstream package should behave
the same way under upstream's own harness.

Failures print the workload's output, which carries the injector's and the
agent's diagnostics — those run at debug level in these images, because that is
where the reason for "no telemetry" almost always is.

The opentelemetry suite is the exception: it asserts on the installed package
set rather than on telemetry, and starts no workload, so a failed assertion
prints no container output. It installs `dash0-opentelemetry` by name with
the package manager's default settings, as a customer does, though from an
unsigned local repository, and checks that every Dash0 package arrives at its
pinned version. It also installs it with weak dependencies turned off, and
checks that no language arrives until one is named.

### Running the end-to-end suites locally

They expect a local Docker daemon, which is what CI uses. Against a VM-backed
or remote daemon the sink listens on your machine's loopback while the
container reaches it through a tunnel, and the suites detect this and say so
rather than timing out. With Colima on Apple Silicon:

```sh
export DOCKER_HOST=unix://$HOME/.colima/default/docker.sock
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock
make e2e ARCH=arm64
```

To run one target of a suite, which is what each CI job does, set
`E2E_TARGET` to its subtest name, the format and the base image:

```sh
E2E_TARGET=rpm/fedora-41 make e2e-python ARCH=arm64
```

`tests/e2e/matrix.sh` prints every suite and target CI runs.

`ARCH` must match the packages under test: `apt` and `dnf` cannot resolve a
package built for another architecture, and emulating one is both slow and a
different code path from what ships.

## Versioning

A package's version is the version of the distribution inside it plus a
packaging revision, so `dpkg -l` or `rpm -q` answers "which distribution is on
this host" without a lookup table:

- `packaging/common/<component>/revision.txt` holds the packaging revision,
  bumped by hand when the packaging around an unchanged distribution changes,
  and reset to 1 whenever the distribution version changes.
- The distribution version comes from one of two pins, never both:
  - `git-ref.txt` for a component built from source. It holds a tag (preferred),
    a branch, or a full commit id. A version tag such as `v0.11.0` names the
    version as well as the source, so it is the only pin needed.
  - `release.txt` for a component fetched from a package registry, or built
    from a commit or branch that names no version. Rewritten by Renovate.

  A component fetched as GitHub release assets also pins the SHA-256 of each
  asset in `release.txt`, one `<tag> <sha256> <label>` line per asset. A
  release asset can be uploaded again under the same name and a tag can be
  moved, so the digest GitHub reports cannot stand in for one committed here.
  Renovate updates the tag and the digest of each line together, and the build
  refuses an asset that does not match. A digest that changes under an
  unchanged tag raises the packaging revision, which the `pins` CI job checks.

  Declaring both when the ref is a version tag is an error: two pins that can
  disagree eventually do, and the result is a package labelled with a version it
  does not contain.

- A component that carries no distribution at all is the exception, and there
  are two. `dash0-opentelemetry` ships no payload of its own, only relations to
  the other packages. Its `release.txt` holds an integer, incremented by hand
  whenever those relations change, so that an installed host upgrades to the
  new set. No CI job enforces that increment yet.

  `dash0-keyring` ships the signing certificate, which Dash0 produces, so there
  is no upstream version to track and Renovate has nothing to resolve. Its
  `release.txt` holds an integer, incremented by hand whenever
  `repo/keys/dash0.asc` changes, because that increment is what makes an
  installed host upgrade to the new certificate. The upgrade replaces the file on
  every host, but an rpm host only acts on the replacement when the rotation
  introduces a new primary key, for the reason recorded in
  `packaging/common/keyring/README.md`. The `pins` CI job fails a pull request
  that changes the certificate without raising the number. That job runs on pull
  requests only, so a commit pushed straight to `main` is not checked.

`4.2.13-2` is therefore the second package built from distribution `4.2.13`. The
revision is the DEB version's `-N` revision and the RPM `Release` field; it is
never part of the RPM `Version`, where a hyphen is illegal.

A `release.txt` that describes a commit rather than a registry release carries a
time stamp ahead of the short commit id. Debian's snapshot convention writes
`+gitYYYYMMDD.hash`; the two differences here, the dot after `git` and the six
extra digits, are explained below:

```
0.11.0+git.20260911103028.773289df
```

`20260911103028` is the UTC committer date and time of the pinned commit, in
`YYYYMMDDHHMMSS` form, and it is the only part of that string that orders. A
commit id is a hash, so it carries no order at all, and both `dpkg` and `rpm`
read its leading digits as a number. Moving the pin from `773289df` to a later
commit whose id begins `9a1b2c3d` would produce `0.11.0+git.9a1b2c3d`, which
sorts *below* the published `0.11.0+git.773289df` under both, so a host asked
to install the package name would keep resolving to the older build. The time
stamp decides the comparison before either algorithm reaches the commit id.
`TestComponentVersionsOrderByPublishTime` catches a version that gets this
wrong, on the pull request that writes it, with no `dpkg` and no `rpm`. The
check that refuses the publish itself with both of them,
`repo/merge-published-pool.sh`.

The dot between `git` and the time stamp carries the ordering on a Debian host
and has to stay. `dpkg` compares the leading non-digit part of each version
before it reads any digit, the rule stated in Debian Policy section 5.6.12 at
https://www.debian.org/doc/debian-policy/ch-controlfields.html , and that part
is `+git.` on one side and `+git` on the other, which `dpkg` orders above
`+git`. Measured on 2026-11-01 with `dpkg` 1.21.23 in `debian:12`, `rpm` 6.0.2
in `fedora:43` and `rpm` 4.20.1 in `fedora:41`: `0.11.0+git.773289df` sorts
*above* `0.11.0+git20260911103028.773289df` under `dpkg` and *below* it under
both `rpm` versions, while `0.11.0+git.773289df` sorts *below*
`0.11.0+git.20260911103028.773289df` under all three. Writing the time stamp
without the dot would therefore make a newer build a downgrade on a Debian host
and an upgrade on a Fedora host, from the same pair of packages. Adding digits
does not rescue it, because `dpkg` has already decided before it reads the
first one.

The six extra digits narrow the window in which two versions can tie. Debian's
eight digit convention ties whenever two pinned commits fall on the same UTC
day, and the comparison then falls back to the commit id, which carries no
order. Fourteen digits narrow that window from one UTC day to one UTC second.

Two commits sharing one UTC committer second still tie on the time stamp and
still fall back to the commit id. If a tie ever does arise, pin a commit from a
different second, or move `git-ref.txt` to a tag and delete `release.txt`,
which removes the problem rather than ordering around it.

`-version` overrides the derivation for throwaway builds.

A bad publish is rolled back by publishing a version that sorts above it, such
as `4.2.14+really4.2.13`. See `docs/rollback.md` for which version
to publish, and `docs/rollback-hosts.md` for what hosts see meanwhile.

## How the upstream builder is used

The upstream `packaging/builder` is an ordinary Go dependency. There is no
`replace` directive, no fork, and nothing to check out alongside this
repository.

Getting there took three upstream changes, all now merged:

- [#125](https://github.com/open-telemetry/opentelemetry-packaging/pull/125) —
  `Relations.Conflicts`/`.Replaces`, which upstream's own vendor recipe requires
  but its builder could not express; `Config.Vendor`/`.Maintainer`/`.License`/
  `.Homepage`, so a package is not stamped `Vendor: OpenTelemetry`; exported
  content helpers, a named `ContentsFunc` type, `GenerateManPage` taking a
  template path, and `Config.NoticeFile`.
- [#127](https://github.com/open-telemetry/opentelemetry-packaging/pull/127) —
  `Config.Release`, the packaging revision, which each format needs in a
  different field.
- [#128](https://github.com/open-telemetry/opentelemetry-packaging/pull/128) —
  converts upstream's own `mkvendor` fixture to build through the builder,
  proving the API is sufficient for a real vendor package using upstream's
  unmodified vendor tests.

The dependency is pinned to a commit pseudo-version rather than a tag, because
the newest release, `v0.0.3`, predates all three. It becomes an ordinary version
pin when the SIG cuts the next tag; nothing else changes.

## Notes on individual packages

### .NET: why the drop-in sets the minimum .NET version

The distribution ships managed assemblies for net6.0 to net10.0, but that range
has to be declared to the injector, not just satisfied by the payload. Before
injecting, the injector reads the application's `.runtimeconfig.json` and skips
any process whose target framework is older than a configured minimum major
version, because attaching a profiler the application's runtime cannot load is
worse than attaching none. The injector's own default is 8, so `dotnet.conf`
sets `dotnet_auto_instrumentation_minimum_dotnet_major_version=6`. Without that
line, every .NET 6 and .NET 7 process on the host would run uninstrumented, and
the only sign would be a line at info level in the injector's output.

### .NET: no musl tree

The injector resolves the agent as `<prefix>/<libc>`, and the package bundles
the glibc tree only. The distribution does publish musl archives, but
musl-based distributions install through apk, which this repository does not
build, so no supported target ever resolves a `musl/` path.

### .NET: where the archives come from

The archive for each architecture comes from the release pinned in
`release.txt`, which also holds the SHA-256 of each archive. The build refuses
an archive that does not match that digest, whatever the GitHub Releases API
reports for it.

### Injector: how it is built

The package is compiled from source rather than repackaged from a release
asset, because the prefix list is a compile-time constant.

- `git-ref.txt` pins the upstream revision: a tag, a branch, or a full commit
  id. Prefer a tag — it is what upstream publishes as a release, it reads as a
  version, and when it is a version tag it also gives the package its version,
  so there is only one thing to keep current.
- Whatever the ref, it is resolved to a commit id before fetching and the
  checkout is verified to be at that id afterwards. A tag that moves mid-build
  fails the build instead of silently changing the package, and the resolved id
  is printed so the build log always records the exact source.
- Tags win over branches when a name is both, and an annotated tag resolves to
  the commit it points at rather than the tag object.
- `zig-version` inside that checkout decides the compiler version, which is
  downloaded and checked against the SHA-256 that ziglang.org publishes.

A build therefore needs `git` and network access, but no preinstalled Zig.

The pin is currently a commit rather than a tag, because the release carrying
the Zig 0.16 build has not been cut yet. When it is, point `git-ref.txt` at the
tag and delete `release.txt`; the build fails if both are present.

The `conf.d` drop-ins ship as plain files rather than conffiles. Moving a file
from `builder.ConfigFile` to `builder.RegularFile` after a release has shipped
also needs `dpkg-maintscript-helper rm_conffile` in the maintainer scripts, or
dpkg keeps the obsolete conffile on disk. The drop-ins moved before the first
release, so they need none.

### Injector: no `%posttrans` hook for replacing upstream's injector

The injector page describes how installing `dash0-injector` over upstream's
`opentelemetry-injector` on an RPM host leaves `/etc/ld.so.preload` without an
injector entry: rpm runs the incoming `%post` before the outgoing `%preun`,
which strips the entry again. A `%posttrans` hook in `dash0-injector` that
reruns the postinstall after all erasures would fix it.

DEB hosts are not affected: dpkg removes the outgoing package before it
configures the incoming one, so `postinst` writes last. Both this and the two
RPM remedies on the injector page were checked on `debian:12` and `fedora:41`.

The package deliberately does not carry one. `%posttrans` is RPM-only, and the
window it protects is empty: this is the first release, so no host has
upstream's injector for it to displace. If that changes, the hook is the fix,
and the limitation section on the injector page goes with it.

### Java: where the jar comes from

A GitHub release of
https://github.com/dash0hq/opentelemetry-java-distribution, pinned in
`release.txt` together with the SHA-256 of the jar. The build refuses a jar
that does not match that digest, whatever the GitHub Releases API reports for
it. This package builds nothing. The package build runs no
JDK and no Gradle and checks out no source, which is why this component pins a
release tag where the Ruby one pins a git ref.

That repository is public, so the build needs no token. A token in
`GITHUB_TOKEN` or `GH_TOKEN` only raises the API rate limit, which repeated
unauthenticated builds from one address can exhaust.

### Java: why the drop-in names a file

`jvm_auto_instrumentation_agent_path` is the one language key that names a
file. The injector appends `/glibc` to
`python_auto_instrumentation_agent_path_prefix` and to
`ruby_auto_instrumentation_agent_path_prefix`, so the Python and Ruby payloads
go under a `glibc` subdirectory. A jar needs no such subdirectory, so the Java
payload sits directly in `/usr/lib/opentelemetry/java`. Getting this wrong in either
direction produces a package that installs cleanly and instruments nothing.

The injector appends `-javaagent:<that path>` to `JAVA_TOOL_OPTIONS` at process
start rather than earlier, because a container entrypoint or a shell profile
may set `JAVA_TOOL_OPTIONS` itself, so its final value is only knowable once
the process exists.

The payload is one jar and no compiled code, so a single `all` / `noarch`
package covers every architecture, as for Node.js. The .NET, Python and Ruby
packages carry native code and are built per architecture.

### Java: how the package identifies itself

The other languages set `dash0.package.name` and `dash0.package.version` from
an entry script the package owns and the injector loads. A Java agent has no
entry script, because the injector contributes only `-javaagent:`, so there is
nowhere for the package to put them.

Instead the package writes `dash0-resource-attributes.properties` into the
same directory as the jar, with the values substituted at build time, and the
distribution's `Dash0PackageResourceProvider` reads it by resolving the code
source of its own class. Every key in that file becomes a resource attribute,
so this package decides which attributes exist and the distribution's code does
not. The provider declares the lowest possible order, so an upstream detector
setting the same key wins, and so does a value in `OTEL_RESOURCE_ATTRIBUTES`.

`Dash0PackageResourceProvider` is a `ResourceProvider`, and a declaratively
configured SDK loads none. Without a configuration file, `DASH0_DISABLE`, the
`telemetry.distro.*` attributes and the `dash0.package.*` attributes arrive
through `ResourceProvider` and `AutoConfigurationCustomizerProvider`. Under a
configuration file, which on most hosts is the shipped one, all three arrive
through `Dash0DeclarativeConfigurationCustomizerProvider`, which the jar
registers under the SDK's `DeclarativeConfigurationCustomizerProvider`. The
same customizer applies `DASH0_OTEL_COLLECTOR_BASE_URL` to each OTLP exporter
that declares no endpoint or the specification default, writes the default
propagators and the `always_on` sampler into a file that declares none, and
inserts the `host`, `process` and `service` detectors into a file that names
none of them.

Upstream registers a second customizer under the same interface,
`ResourceCustomizerProvider`, which inserts the detector named
`opentelemetry_javaagent_distribution` into every parsed model whatever the
file lists, and that detector reports `telemetry.distro.name=opentelemetry-javaagent`
with the agent jar's own `Implementation-Version`. The Dash0 customizer
overwrites both through `resource.attributes`, which `ResourceFactory` applies
after every detector.

The shipped file is read by default because of
`Dash0DefaultConfigurationFileProvider`, which the upstream agent does not
carry. That is why, after switching back to the upstream package, every JVM is
configured from the environment until something sets `OTEL_CONFIG_FILE`.

### Keyring: why the repository definitions are plain files

Marking them as configuration would undo the paragraph above on the apt side.
Two builds of `dash0-keyring` were compared, one staging the two definitions
with `builder.RegularFile` and one with `builder.ConfigFile`, each installed
with `dpkg -i` or `rpm -i` and then removed with `dpkg -r` or `rpm -e`.
Observed by experiment on 2026-11-02 on `debian:12` (12.15) with dpkg 1.21.23
and on `fedora:41` with rpm 4.20.1:

| Build | Host | File untouched | File edited |
| --- | --- | --- | --- |
| plain | dpkg | removed | removed |
| plain | rpm | removed | removed |
| conffile | dpkg | left on disk | left on disk |
| conffile | rpm | removed | renamed to `dash0.repo.rpmsave` |

dpkg keeps a conffile through `remove` whether or not it was edited, and only
`dpkg --purge` deletes it, which `apt-get remove` and `apt-get autoremove` do
not run. A conffile build would therefore leave
`/etc/apt/sources.list.d/dash0.sources` behind on every apt host, naming a
keyring file the same transaction had just deleted, which is the exact state
this package exists to prevent. rpm's `%config(noreplace)` is survivable,
because `.rpmsave` is not an extension dnf reads, but the two formats are built
from one description and the dpkg answer decides it.


Observed by experiment on 2026-11-02 on `debian:12` (12.15) with apt 2.6.1 and
dpkg 1.21.23, and on `fedora:41` with dnf5 5.2.17.0 and rpm 4.20.1, installing
both packages through `apt-get` and `dnf` from a local repository signed with a
throwaway key whose certificate stood in for the one this package carries.

### Node.js: how `register.js` passes on the endpoint

`register.js` copies `OTEL_EXPORTER_OTLP_ENDPOINT` into
`DASH0_OTEL_COLLECTOR_BASE_URL` before it loads the distribution. Without a
configuration file, that is the variable the distribution reads its endpoint
from. With one, the distribution only uses it as the default for
`OTEL_EXPORTER_OTLP_ENDPOINT`, and the endpoint comes from the file.

### Python: the `sitecustomize.py` wrapper

The distribution ships its own bootstrap inside the wheel, at
`dash0/opentelemetry/injector/sitecustomize.py`, and documents that whoever
builds an injectable tree copies it to `<dir>/sitecustomize.py`.

This package does not copy it; it wraps it. The wrapper sets
`dash0.package.name` and `dash0.package.version` in `OTEL_RESOURCE_ATTRIBUTES`
with the values baked in at build time, then executes the bootstrap with
`__file__` pointing at the wrapper's own path. That path is the only thing the
bootstrap reads `__file__` for (it derives its site directory from it), so the
bootstrap behaves exactly as if it had been copied, and the vendored file stays
byte-identical to what the wheel published. If the bootstrap stands down, the
wrapper withdraws both attributes again.

The drop-in names a prefix, `python_auto_instrumentation_agent_path_prefix`,
and the injector appends `/glibc`, so the tree it puts on `PYTHONPATH`
is `/usr/lib/opentelemetry/python/glibc`.

### Python: why only `abi3` wheels

The dependency closure is resolved for Python 3.10, the lowest version the
distribution supports, and only `abi3` and pure-Python wheels are accepted.
One native wheel survives that filter, `psutil`, and it is built against the
stable ABI, so it imports on any CPython from 3.10 onward. The package is still
per-architecture, because of `psutil`.

Upstream's Python package resolves with `--abi cp311` instead, which pulls in
version-specific wheels such as `wrapt`'s and ties the package to a single
interpreter minor version. Accepting only `abi3` avoids that; the cost is
`wrapt`'s pure-Python fallback, which is slower on the instrumentation hot path
than its compiled variant.

### Python: what the shipped configuration file has to name

A setting a configuration file omits is not automatically left to its `OTEL_`
variable. What decides it is whether the configuration layer hands the SDK
object a `None` for that setting or substitutes a default of its own first.
Where it passes `None` through, the SDK reads the variable itself; where it
substitutes, the variable is discarded before the SDK ever sees it. Checked
against `dash0-opentelemetry` 0.4.1, the exporter timeout and the four
`OTEL_BSP_*` settings are passed as `None`, while the metric export interval
and timeout and the four `OTEL_BLRP_*` settings are substituted. The shipped
file therefore names the six substituted settings, interpolating the variables,
and none of the `OTEL_BSP_*` ones.

The shipped file lists no upstream resource detectors, unlike the Node.js one.
The Python distribution reports no `host.*` or `process.*` attributes without a
configuration file, so listing those two would widen the resource rather than
preserve it, and `dash0_service_name` already wraps the upstream `service`
detector, so listing both would generate two `service.instance.id` values.

### Python: why the shipped file declares its propagators

A configuration file that omits the `propagator` block falls back to the noop
propagator the schema prescribes, and whether that is safe depends on which
package reads the file.

With this package it is safe. `dash0-opentelemetry-configuration`
0.66b2.post1, which `dash0-opentelemetry` 0.4.1 requires, returns a
`_NoOpTextMapPropagator` whose `extract` yields a root context when it is given
`None`. A file with no `propagator` key loads, and instrumented HTTP requests
keep working.

With the upstream Python package it is not safe. That SDK builds an empty
`CompositePropagator` for the noop case. An empty composite returns its
`context` argument unchanged from `extract`, and
`opentelemetry.propagate.extract` passes `context=None`, so the call yields
`None` instead of a root context. The instrumentation attaches that `None` as
the current context, and every later lookup on that thread fails with
`AttributeError: 'NoneType' object has no attribute 'get'`, breaking every
instrumented HTTP request. Reported as
https://github.com/open-telemetry/opentelemetry-python/issues/5803, still open
on 2026-10-29. The counterpart against the Dash0 distribution,
https://github.com/dash0hq/opentelemetry-python-distribution/issues/92, is what
0.65b0.post1 fixed.

### Ruby: the tree and the entry file

The drop-in names a prefix, `ruby_auto_instrumentation_agent_path_prefix`, and
the injector appends `/glibc`, so the tree it uses is
`/usr/lib/opentelemetry/ruby/glibc`. The tree is laid out like a gem
installation directory, with the distribution and its dependency closure under
`gems/`. The distribution puts the `lib` directories of its bundled gems on the
load path itself, without Bundler.

`opentelemetry-auto-instrumentation.rb` is a wrapper around the distribution's
own entry point. Before requiring it, the wrapper sets `dash0.package.name` and
`dash0.package.version` in `OTEL_RESOURCE_ATTRIBUTES`, with the values baked in
at build time, and copies `OTEL_EXPORTER_OTLP_ENDPOINT` to
`DASH0_OTEL_COLLECTOR_BASE_URL`, without a trailing slash, when no
configuration file is in effect and `DASH0_OTEL_COLLECTOR_BASE_URL` is unset.
If the distribution stands down, the wrapper withdraws both attributes again.

### Ruby: the gem closure

The gem closure is the one pinned by the distribution's own
`packaging/Gemfile.lock`, so the package ships exactly what the distribution is
tested with. One gem has a native extension, `google-protobuf`, and its glibc
variant ships it prebuilt for every supported Ruby minor version, so the
package works across Ruby versions but is built per architecture. No native
code is compiled when building the package.

`bigdecimal` is left out. `google-protobuf` declares it, but its prebuilt
variants never load it.
