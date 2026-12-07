# What hosts see during a rollback

`docs/rollback.md` says what to publish to supersede a bad package. This
document covers what hosts already hold while that happens: how long they take
to see a publish, what a host pinned to a version does, and how to pin the previous
version until the fix ships.

The examples use `dash0-nodejs-autoinstrumentation`, with `4.2.13-1` as the
last good version, `4.2.14-1` as the broken one, and `4.2.14+really4.2.13-1` as
the rollback.

## Every version stays installable

The deb index lists every version in the pool, because
`repo/generate-apt-repo.sh:58-60` runs `dpkg-scanpackages -m`, the short form
of `--multiversion`.

The rpm index lists every version as well, because `createrepo_c` indexes every
package in the directory (`repo/generate-rpm-repo.sh:105`).

apt and dnf install the highest version unless asked for another. Since the
pool is never pruned, two things follow:

- A host can pin the previous version while the fix is on its way.
- The broken version stays installable, forever, by anyone who asks for it by
  version.

## How long a host takes to see a publish

Two caches sit between a publish and a host: the CDN and the host itself.

The CDN serves `Release`, `InRelease` and `repomd.xml` for at most 60 seconds
after a publish, from the `public, max-age=60, must-revalidate` header that
`repo/publish-repo.sh:79` sets. Packages and by-hash indexes get
`public, max-age=31536000, immutable` (`repo/publish-repo.sh:75`), which is
safe because their paths never hold different bytes.

CloudFront honors those headers: its default TTL is 60 seconds and it sets no
minimum. The publish also invalidates the metadata paths
(`repo/publish-repo.sh:165`).

The host cache differs by format.

apt expires metadata only when `Release` sets `Valid-Until`, and
`repo/generate-apt-repo.sh` sets none. A deb host reads new metadata whenever
`apt-get update` runs, and not otherwise.

dnf keeps metadata for 48 hours. `metadata_expire` defaults to 172800 seconds
on dnf4 and dnf5, and the repo file in `packaging/common/keyring/README.md`
does not set it. Until it expires, `dnf upgrade` and `dnf install` use the
cached metadata, and so does `dnf makecache` on dnf5. An rpm host can take up
to 48 hours to see the broken version, and up to 48 hours more to see the
rollback, unless someone runs dnf with `--refresh`.

## Hosts on the broken version

| The host | What happens once the host sees the rollback |
|---|---|
| Upgrades normally | Its next upgrade installs the rollback. |
| Installed the broken version by version, and nothing holds it | The same: its next upgrade installs the rollback. |
| Holds or version-locks the broken version | It stays on the broken version. Nothing published moves it. |
| Installs the package by name for the first time | It gets the rollback. |
| Asks for the broken version by version | It gets the broken version. |

A deb host sees the rollback at its next `apt-get update`. An rpm host sees it
once its dnf cache expires, up to 48 hours later, so until then `dnf upgrade`
and a first `dnf install` still get the broken version. Run dnf with
`--refresh` to see the rollback at once.

To move a host that holds the broken version, remove the hold and upgrade.

On a deb host:

```
apt-mark unhold dash0-nodejs-autoinstrumentation
apt-get update
apt-get install dash0-nodejs-autoinstrumentation
```

On an rpm host:

```
dnf versionlock delete dash0-nodejs-autoinstrumentation
dnf upgrade --refresh dash0-nodejs-autoinstrumentation
```

## Pinning the previous version until the fix ships

A host that cannot wait for the rollback can go back to the previous version
now and hold it there. Pin only the package that broke. No dependency
between Dash0 packages carries a version: the runtime packages point at virtual
names (`README.md:8-12`), and every package depends on `dash0-keyring` by name
alone (`internal/components/components.go:117-120`). The other Dash0 packages
are not held back.

On a deb host, `apt-get install -y` downgrades only with `--allow-downgrades`:

```
apt-get install -y --allow-downgrades dash0-nodejs-autoinstrumentation=4.2.13-1
apt-mark hold dash0-nodejs-autoinstrumentation
```

On an rpm host, `versionlock` is built into dnf5. dnf4 needs the
`python3-dnf-plugin-versionlock` package, which the Rocky Linux 8 and Amazon
Linux 2023 images do not install.

```
dnf downgrade --refresh dash0-nodejs-autoinstrumentation-4.2.13-1
dnf versionlock add dash0-nodejs-autoinstrumentation-4.2.13-1
```

The host then stays on `4.2.13-1` through the rollback and any later release.
Once the rollback is out, remove the pin with the commands in the previous
section.

## The by-hash indexes

The deb `Release` names each `Packages` index by its SHA-256 and sets
`Acquire-By-Hash: yes` (`repo/generate-apt-repo.sh:85`), so apt fetches the
index from `by-hash/SHA256/<hash>` rather than from its plain path.
`repo/generate-apt-repo.sh:104-109` writes those copies. `repo/publish-repo.sh`
uploads them before any metadata (`:106-114`), and the sync that replaces the
plain-path indexes leaves them out (`:131-135`). A by-hash object never
changes content and is never deleted, so every index that any `Release` ever
named is still in the bucket.

Each publish does upload the current by-hash files again, because they are
written fresh and `aws s3 sync` compares modification times. The bytes are the
same, but S3 records a new version, so an object's `LastModified` is the last
publish that named it, not the first. Nothing prunes them.

rpm gets the same property differently. `createrepo_c` names each metadata file
after its own content hash, and the repodata sync has no `--delete`
(`repo/publish-repo.sh:140-144`). Every file any `repomd.xml` ever named is
still in the bucket.

Two things depend on those objects staying:

- A host that read the previous `Release` just before a publish fetches the
  indexes it names. The CDN serves that `Release` for at most 60 seconds, so
  this needs the objects for 60 seconds.
- The maintainers can restore older metadata as a stopgap during a rollback.
  A restored `Release` or `repomd.xml` names older objects, so this needs them
  for as long as an older version can be restored.

Anything that prunes these objects later must keep every object that the
current version, or any noncurrent version, of `Release` or `repomd.xml` still
names.

## Checked

These were run on 2026-11-19 against repositories built with
`repo/generate-apt-repo.sh` and `repo/generate-rpm-repo.sh` and served over
HTTP, with by-hash and hashed files kept and the rest replaced, as
`repo/publish-repo.sh` does. The deb repository was signed with a throwaway
key. The rpm repository was unsigned, with `gpgcheck=0` and `repo_gpgcheck=0`.

On deb, with apt 2.0 in `ubuntu:20.04`, apt 2.6.2 in `debian:12` and apt 3 in
`debian:13`:

- A host that held `4.2.13-1` stayed on it after `4.2.14-1` and after the
  rollback were published. After `apt-mark unhold`, it upgraded to the
  rollback.
- A host that held `4.2.14-1` stayed on it after the rollback. Without the
  hold, it upgraded to the rollback.
- `apt-get install -y` of `4.2.13-1` over the rollback failed without
  `--allow-downgrades`, and succeeded with it.
- A by-hash index named by a replaced `Release` was still served.

On rpm, with dnf5 5.2.17 in `fedora:41` and dnf 4.7.0 in `rockylinux:8`:

- `metadata_expire` was 172800 on both, and on dnf 4.14 in `amazonlinux:2023`.
- Right after a publish, `dnf upgrade` without `--refresh` did not see the new
  version on either. `dnf makecache` saw it on dnf 4.7.0 and not on dnf5.
- A host locked at `4.2.13-1` stayed on it through the rollback. After
  `dnf versionlock delete`, it upgraded to the rollback. An unlocked host on
  `4.2.14-1` upgraded to the rollback too.
- `python3-dnf-plugin-versionlock` was not installed in `rockylinux:8` or
  `amazonlinux:2023`. `dnf versionlock` worked in `fedora:41` without it.
