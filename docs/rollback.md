# Rolling back a bad publish

A package that ships broken cannot be taken back. The fix is always to publish
another package that sorts above it. This document says which version to give
that package and how to get it out.

## Why deleting does not work

The repository is append-only. A filename already in the published pool is
never written again (`repo/merge-published-pool.sh:45-49`), and package objects
carry a one-year immutable cache header.

Deleting the package does not help either. A host that has run `apt update` or
`dnf makecache` since the publish holds an index listing the broken version.
With the file gone, its next install fails with a 404 instead of installing a
broken package, which is worse.

So the only way out is forward: a new package, at a new filename, with a
version that apt and dnf prefer over the broken one.

## The rule every rollback has to satisfy

`repo/merge-published-pool.sh:204-223` refuses a publish when a package it adds
does not sort above every published package of the same name and architecture.
It compares deb versions with `dpkg --compare-versions` (`:198`) and rpm
versions with `rpm.vercmp` (`:200`).

A version is `<release.txt>-<revision.txt>`, so `4.2.14-1` is revision 1 of
distribution 4.2.14. The upstream part is compared first, and the revision only
breaks a tie (`:239-243`).

## Pick the case

Work out which change broke the package, then follow the matching case.

### A. The packaging broke

The bad publish raised `revision.txt` around an unchanged distribution, for
example `4.2.13-1` to `4.2.13-2`. Revert the packaging change and raise
`revision.txt` again, to `4.2.13-3`. No special version is needed.

### B. The distribution broke, and a fixed release exists

Raise `release.txt` to the fixed release and reset `revision.txt` to 1. This is
the normal path for a bad upstream release, and it ends the incident.

### C. The distribution broke, and you need its previous content back

No fixed release exists yet, so the package has to ship the earlier content
under a version that sorts above the broken one. Write the version as

```
<broken>+really<previous>
```

and reset `revision.txt` to 1. To go from a broken `4.2.14-1` back to the
content of `4.2.13`:

```
4.2.14+really4.2.13-1
```

What to edit depends on where the component takes its content from:

| Component | Content comes from | Edit |
|---|---|---|
| nodejs, python | `release.txt` | Set `release.txt` to `4.2.14+really4.2.13`. |
| java, dotnet | `release.txt`, with asset digests | Set the version on every asset line to `v0.2.0+really0.1.0`, and restore the digests from the commit that pinned `v0.1.0`. |
| injector, ruby | `git-ref.txt` | Point `git-ref.txt` at the previous commit id, and set `release.txt` to `<broken>+really<previous>`. |

For nodejs, python, java and dotnet, the build fetches the version after the
last `+really` (`fetch.ContentVersion` in `internal/fetch/fetch.go`), while the
package reports the whole string. A leading `v` carries over, so
`v0.2.0+really0.1.0` fetches the tag `v0.1.0`.

For injector and ruby, `release.txt` names the version and nothing more, so the
string is longer:

```
0.11.0+git.20261001120000.abcdef12+really0.11.0+git.20260911103028.773289df
```

nfpm writes that string into both formats unchanged.

Point `git-ref.txt` at a commit id even when the previous release was a tag,
and use the commit id that tag names. The build refuses a tag pin beside a
`release.txt` (`internal/components/version.go:81-84`), and deleting
`release.txt` to satisfy it leaves the previous version, which the merge check
refuses for not sorting above the broken one.

### D. The keyring's certificate broke

`dash0-keyring` ships `repo/keys/dash0.asc`, and its version is the integer in
`packaging/common/keyring/release.txt`. Restore the previous certificate, raise
that integer, and reset `revision.txt` to 1. The `pins` job requires the
integer to increase whenever the certificate changes
(`.github/workflows/ci.yml:177-189`), and it compares integers (`:183`), so a
`+really` version cannot pass it. Like any other `release.txt` change, it also
requires `revision.txt` to be 1 (`:144-145`).

If the keyring's packaging broke and the certificate did not, that is case A.
Every other package depends on `dash0-keyring`, so a broken keyring blocks
installing any of them.

## Why +really

`+really` is the Debian convention for exactly this. Debian Policy section
5.6.12.1 (https://www.debian.org/doc/debian-policy/ch-controlfields.html) gives
the example `2.3+really2.2-1`, and says not to use an epoch to roll a version
back. Debian shipped `5.6.1+really5.4.5-1` to roll back the backdoored xz.

The Fedora convention for a version that goes backwards is to raise the
`Epoch`. This repository uses `+really` for rpm as well, for four reasons:

- The builder has no field for an epoch, so setting one needs a change to
  opentelemetry-packaging first.
- rpm filenames leave the epoch out. `1:4.2.13-1` would get the filename of the
  published `4.2.13-1`, the published bytes would win, and the publish would
  ship nothing.
- The catalog in `merge-published-pool.sh:183` reads `%{VERSION}-%{RELEASE}`
  without the epoch, so it would refuse the build.
- An epoch can never be dropped. Every later release of the package would have
  to carry it, while a `+really` version goes away at the next release.

rpm reads `+` as a separator, and the extra segments make the version sort
higher, so the same string orders the same way in both formats.

## Checked against the publish

These comparisons were run with the commands from `merge-published-pool.sh:198`
and `:200`, using dpkg 1.22.22 in `debian:trixie` and rpm 6.0.2 in `fedora:43`,
on 2026-11-18.

| Comparison | dpkg | rpm |
|---|---|---|
| `4.2.14+really4.2.13-1` above `4.2.14-1` | yes | yes |
| `4.2.15-1` above `4.2.14+really4.2.13-1` | yes | yes |
| `0.2.0+really0.1.0-1` above `0.2.0-1` | yes | yes |
| `0.2.1-1` and `0.3.0-1` above `0.2.0+really0.1.0-1` | yes | yes |
| injector rollback above `0.11.0+git.20261001120000.abcdef12-1` | yes | yes |
| `0.11.0+git.20261015090000.0123abcd-1` above the injector rollback | yes | yes |
| `0.12.0-1` above the injector rollback | yes | yes |
| `4.2.14-2` above `4.2.14+really4.2.13-1` | **no** | **no** |

Deb and rpm packages built from `4.2.14+really4.2.13`,
`4.2.13+git.ffee1234+really4.2.13` and `v0.2.0+really0.1.0` report those
versions, without the leading `v`, in the deb `Version` field and the rpm
`%{VERSION}-%{RELEASE}`, which are the fields the merge check reads. The nodejs
builds installed `@dash0/opentelemetry` 4.2.13, and both java packages carry
the agent jar whose SHA-256 is the one pinned for `v0.1.0`.

A rollback was also rehearsed end to end on 2026-11-18, with the bucket
replaced by a local directory:

- `merge-published-pool.sh`, unchanged, in `ubuntu:24.04` with rpm 4.18.2 and
  dpkg 1.22.6, accepted `4.2.13+really4.2.12-1` over a published `4.2.13-1`.
  It refused a plain `4.2.12-1`, and refused `4.2.13-2` once the rollback was
  published.
- `generate-apt-repo.sh` and `generate-rpm-repo.sh` indexed the merged pool,
  and the apt index listed both versions.
- On Debian 12, Fedora 41, Rocky Linux 8 and Amazon Linux 2023, a host with
  `4.2.13-1` installed upgraded to `4.2.13+really4.2.12-1`, and a new host
  installed it. The installed `@dash0/opentelemetry` was 4.2.12 in every case.

## Leaving a rollback

The next real release ends it. When upstream publishes `4.2.15`, Renovate
proposes it, `release.txt` goes back to a plain version, and `revision.txt`
resets to 1. Nothing about the rollback needs undoing.

Two things to watch:

- **A revision bump does not get back to the broken version.** `4.2.14-2` sorts
  below `4.2.14+really4.2.13-1`, as the last row of the table shows. If the
  upstream release was fine and our packaging was at fault, that is case A, not
  case C. Once a `+really` version is out, the way forward is a newer release
  or another `+really`.
- **A second rollback appends.** To go back further, from
  `4.2.14+really4.2.13` to the content of `4.2.12`, publish
  `4.2.14+really4.2.13+really4.2.12`. It sorts above the first rollback, and
  the build fetches the version after the last `+really`.

Ruby versions carry a commit id with no time stamp (see Versioning in the
README). Whether the next ruby snapshot sorts above a ruby rollback depends on
the commit ids, as it does for any ruby update today. The merge check refuses
the publish when it does not.

## Publishing the rollback

1. Open a pull request with the change to `main`. The `pins` job checks that
   `revision.txt` was reset to 1 when the version changed, or raised when only
   a digest changed. `TestComponentVersionsOrderByPublishTime` judges a
   `+really` version by the version before `+really`.
2. Merge it once CI is green.
3. Run the `Publish to packages.dash0.com` workflow from `main`, typing
   `publish` to confirm. It builds every component, adds only the packages not
   already published, and runs the merge check. It also runs
   `verify-published-repository.yml` against what it uploaded.
4. If the merge check refuses the publish, read the error: it names the
   package and the published version it failed to sort above. If the log warns
   that the publish ships nothing, the new version produced a filename already
   in the pool.

The repository metadata is served with a 60 second cache
(`repo/publish-repo.sh:79`). A deb host picks up the rollback on its next
`apt-get update` after that. An rpm host can take up to 48 hours, because dnf
caches metadata itself, unless it runs with `--refresh`. Hosts install the
rollback on their next upgrade, or on an install of the package name.
`docs/rollback-hosts.md` covers hosts that hold a version.

## Renovate during a rollback

Observed with Renovate 41 in local dry-run mode on 2026-11-18:

- nodejs and python: Renovate reads `4.2.13+really4.2.12` as `4.2.13` and
  proposes the next release, here `4.2.15`, which ends the rollback.
- java and dotnet: Renovate looks up the release tagged with the whole pin,
  which does not exist. Left alone it would propose the next tag without its
  digests. A rule in `.github/renovate.json5` turns Renovate off for a
  GitHub asset pin while it carries `+really`, so move those pins forward by
  hand. Without a `+really` pin the rule changes nothing.

While `.github/renovate.json5` holds the distribution pins for dependency
dashboard approval, the nodejs and python proposals wait under Pending Approval
on the dashboard instead of opening a pull request. Tick the checkbox there to
get the pull request that ends the rollback.

## Related

- `docs/rollback-hosts.md`: what hosts already hold during a rollback, and how
  to pin the previous version.
- Dash0 maintainers: the on-call runbook for a bad publish, including who
  declares it and who is told, is kept in Dash0's internal documentation.
