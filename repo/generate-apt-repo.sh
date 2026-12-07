#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Generate APT repository metadata from .deb packages, optionally signed.
# This script is meant to run inside a Debian-based container.
#
# Usage: generate-apt-repo.sh <repo_dir>
#
# Expected structure:
#   <repo_dir>/pool/*.deb
#
# Generated structure:
#   <repo_dir>/dists/stable/Release[.gpg]
#   <repo_dir>/dists/stable/InRelease
#   <repo_dir>/dists/stable/main/binary-{amd64,arm64,all}/Packages[.gz]
#   <repo_dir>/dists/stable/main/binary-*/by-hash/SHA256/<sha256>
#
# Signing is opt-in through GPG_KEY_ID. Unset, this produces the unsigned
# repository the end-to-end suites use, which is why those suites need no
# signing infrastructure to run.
#
# There is deliberately no per-package signature. apt does not verify one:
# trust flows from the OpenPGP signature over Release, through the checksums in
# Release to Packages, and through the checksums in Packages to each .deb. A
# debsigs/_gpgorigin signature inside the .deb is a different mechanism that apt
# ignores by default, so producing one would cost a signing operation per
# package and change nothing a client checks. RPM is the opposite case and does
# sign each package -- see generate-rpm-repo.sh.

set -euo pipefail

REPO_DIR="${1:-.}"
GPG_KEY_ID="${GPG_KEY_ID:-}"

if ! command -v dpkg-scanpackages &>/dev/null; then
    apt-get update -qq && apt-get install -y -qq --no-install-recommends dpkg-dev gzip
fi
if [ -n "$GPG_KEY_ID" ] && ! command -v gpg &>/dev/null; then
    apt-get update -qq && apt-get install -y -qq --no-install-recommends gnupg
fi

cd "$REPO_DIR"

if [ ! -d pool ] || [ -z "$(ls -A pool/*.deb 2>/dev/null)" ]; then
    echo "ERROR: No .deb packages found in ${REPO_DIR}/pool/" >&2
    exit 1
fi

mkdir -p dists/stable/main/binary-amd64
mkdir -p dists/stable/main/binary-arm64
mkdir -p dists/stable/main/binary-all

# dpkg-scanpackages needs the path relative to the repo root.
# -m, or dpkg-scanpackages keeps only the newest version of each name and the
# pool's earlier versions go unlisted. createrepo_c needs no equivalent.
dpkg-scanpackages -m --arch amd64 pool > dists/stable/main/binary-amd64/Packages
dpkg-scanpackages -m --arch arm64 pool > dists/stable/main/binary-arm64/Packages
dpkg-scanpackages -m --arch all pool > dists/stable/main/binary-all/Packages

gzip -kf dists/stable/main/binary-amd64/Packages
gzip -kf dists/stable/main/binary-arm64/Packages
gzip -kf dists/stable/main/binary-all/Packages

cd dists/stable

cat > Release << 'EOF'
Origin: Dash0
Label: Dash0
Suite: stable
Codename: stable
Architectures: amd64 arm64 all
Components: main
Description: Dash0 OpenTelemetry auto-instrumentation packages for Linux
EOF

# Acquire-By-Hash lets a client fetch an index by its content hash rather than
# by path. It is what stops a publish from breaking clients mid-update: a client
# that already read an older Release can still resolve the indexes that Release
# names, even though the path now holds newer content. Without it, the window
# between uploading indexes and uploading Release is a hash mismatch for
# everyone who fetches during it -- and behind a CDN that window is as long as
# the cache TTL, not as long as the upload.
echo "Acquire-By-Hash: yes" >> Release

# APT requires a valid Date field. Without it, newer apt versions reject the
# repository metadata ("W: Invalid 'Date' entry in Release file") and fail to
# locate any package. The date must be in RFC 5322 format and in UTC.
echo "Date: $(date -u '+%a, %d %b %Y %H:%M:%S UTC')" >> Release

echo "MD5Sum:" >> Release
for f in main/binary-*/Packages*; do
    [ -f "$f" ] && echo " $(md5sum "$f" | cut -d" " -f1) $(stat -c%s "$f") $f" >> Release
done

echo "SHA256:" >> Release
for f in main/binary-*/Packages*; do
    [ -f "$f" ] && echo " $(sha256sum "$f" | cut -d" " -f1) $(stat -c%s "$f") $f" >> Release
done

# The by-hash copies have to exist before Release is published, because Release
# is what points at them.
for f in main/binary-*/Packages*; do
    [ -f "$f" ] || continue
    hash=$(sha256sum "$f" | cut -d" " -f1)
    mkdir -p "$(dirname "$f")/by-hash/SHA256"
    cp "$f" "$(dirname "$f")/by-hash/SHA256/$hash"
done

if [ -n "$GPG_KEY_ID" ]; then
    # Both forms, because clients differ: InRelease is the inline clearsigned
    # file modern apt prefers, Release.gpg the detached signature older clients
    # and some tooling still fetch. Publishing only one silently excludes a
    # class of client rather than failing loudly.
    rm -f InRelease Release.gpg
    gpg --batch --yes --local-user "$GPG_KEY_ID" --clearsign --output InRelease Release
    gpg --batch --yes --local-user "$GPG_KEY_ID" --detach-sign --armor --output Release.gpg Release
    echo "Signed Release with $GPG_KEY_ID"
else
    echo "GPG_KEY_ID unset: repository is UNSIGNED (apt needs [trusted=yes])"
fi

echo "=== APT Repository Generated ==="
cat Release
