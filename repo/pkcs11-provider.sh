#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Fetch the PKCS#11 provider that signs with the KMS key, and prove it can be
# loaded on this host.
#
# Usage: pkcs11-provider.sh DEST
#
# Writes the provider to DEST, executable, and exits non-zero without leaving
# it there unless all of these hold:
#
#   - the host is x86_64, the only architecture a provider asset is pinned for
#   - the download matches PKCS11_SHA256
#   - every shared library it links against, and every symbol it imports
#     from them, resolves
#
# The publish workflow runs this twice: once in a job before the production
# approval, so that a runner image unable to load the provider fails the run
# before anyone approves it, and again through kms-gpg-bridge.sh in the job that
# signs.

set -euo pipefail

DEST="${1:?usage: pkcs11-provider.sh DEST}"

# Pinned by version and verified by digest, like every action in this
# repository. The provider is a .so that signs with the release key, so
# fetching "latest" would mean an unreviewed binary in the signing path.
#
# v0.0.18 was checked rather than taken on trust. Upstream builds it in
# CircleCI, not by hand: .circleci/config.yml job build-noble-amd64 compiles
# tag v0.0.18, commit d5035f192185904dae6b37f52553a695db73df8e, on
# ubuntu-2404 against aws-sdk-cpp 1.11.822, which is sha256-pinned there too,
# and publish-github-release uploads it for tags only. The digest below is the
# one GitHub reports for that asset.
#
# What that does not give: the tag is unsigned, upstream publishes no build
# attestation, and ghr is invoked with -delete, so a release can be replaced.
# The digest is what makes that replacement fail here. Nothing is reproducible
# from source, so this binary is trusted because CircleCI built it from a
# readable commit, not because we rebuilt it.
PKCS11_VERSION="v0.0.18"
PKCS11_SHA256="8bcf06882e16c4bdadc2e501e09b092a2351c4d3925c9f91d82e2b5596251f1d"
PKCS11_ASSET="aws_kms_pkcs11-ubuntu24.04-x86_64.so"

# The provider links against libjson-c.so.5 and libcurl.so.4, which no other
# package installed for signing pulls in. GitHub's ubuntu-24.04 image carries
# both today, but nothing guarantees it will keep doing so. The other libraries
# it needs (libcrypto, libz, libstdc++ and glibc) are part of every Ubuntu
# install. curl downloads the provider; a minimal image does not have it.
PACKAGES=(curl libjson-c5 libcurl4t64)

log() { echo "[pkcs11-provider] $*" >&2; }

if [ "$(uname -m)" != "x86_64" ]; then
    echo "ERROR: ${PKCS11_ASSET} is an x86_64 build and this host is $(uname -m)" >&2
    echo "Pin a provider asset for this architecture before running here." >&2
    exit 1
fi

"$(dirname "${BASH_SOURCE[0]}")/apt-install-missing.sh" pkcs11-provider "${PACKAGES[@]}"

# A provider left at DEST by an earlier run was not verified by this one.
rm -f "$DEST"
mkdir -p "$(dirname "$DEST")"
partial="${DEST}.partial"
trap 'rm -f "$partial"' EXIT

log "fetching aws-kms-pkcs11 ${PKCS11_VERSION}"
if ! curl -fsSL -o "$partial" \
        "https://github.com/JackOfMostTrades/aws-kms-pkcs11/releases/download/${PKCS11_VERSION}/${PKCS11_ASSET}"; then
    echo "ERROR: could not download ${PKCS11_ASSET} ${PKCS11_VERSION}" >&2
    exit 1
fi

if ! echo "${PKCS11_SHA256}  ${partial}" | sha256sum -c - >&2; then
    echo "ERROR: ${PKCS11_ASSET} does not match the pinned sha256" >&2
    exit 1
fi

# gnupg-pkcs11-scd dlopens the provider in the middle of signing, where a
# missing library or symbol surfaces as a generic card error. ldd names it here
# instead. -r performs the relocations, so a library present under the right
# soname but missing a symbol the provider imports is reported too.
unresolved=$(LC_ALL=C ldd -r "$partial" 2>&1 | awk '/not found|undefined symbol/ {print "  " $0}')
if [ -n "$unresolved" ]; then
    echo "ERROR: ${PKCS11_ASSET} needs libraries or symbols this host does not have:" >&2
    echo "$unresolved" >&2
    echo "Install the packages that provide them before signing." >&2
    exit 1
fi

chmod +x "$partial"
mv "$partial" "$DEST"
log "${PKCS11_ASSET} verified and loadable at ${DEST}"
