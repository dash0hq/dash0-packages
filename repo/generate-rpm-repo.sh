#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Generate RPM repository metadata from .rpm packages, optionally signed.
# This script is meant to run inside a Fedora/RHEL-based container.
#
# Usage: generate-rpm-repo.sh <repo_dir>
# Environment:
#   GPG_KEY_ID    optional; signs everything when set, see below
#   RESIGN_LIST   optional; a file naming the .rpm files to re-sign, one
#                 basename per line. Unset, every .rpm in <repo_dir>/packages
#                 is re-signed.
#
# Expected structure:
#   <repo_dir>/packages/*.rpm
#
# Generated structure:
#   <repo_dir>/packages/repodata/repomd.xml[.asc]
#   <repo_dir>/packages/repodata/{primary,filelists,other}.xml.gz
#
# Signing is opt-in through GPG_KEY_ID. Unset, this produces the unsigned
# repository the end-to-end suites use.
#
# RESIGN_LIST exists for the publish workflow, where <repo_dir>/packages holds
# the packages already published alongside the ones this run built. Re-signing
# a published package would rewrite its bytes at a path the CDN caches for a
# year, so only the new ones are signed and the published ones are left exactly
# as they are. The published ones carry a signature already, made by an earlier
# run. See merge-published-pool.sh.
#
# repomd.xml is signed either way, because it is regenerated either way.
#
# Unlike apt, dnf checks two independent things, and they are separate client
# switches:
#
#   gpgcheck=1       verifies the signature inside each package
#   repo_gpgcheck=1  verifies the detached signature over repomd.xml
#
# So each package is signed here as well as the metadata. Signing only the
# metadata leaves gpgcheck=1 failing on every package; signing only the packages
# leaves the index unauthenticated, so an attacker who can rewrite it can hide
# or downgrade packages that are individually valid.
#
# IMPORTANT: createrepo_c (not legacy createrepo) preserves the weak dependency
# metadata (Suggests/Recommends) this package graph depends on.

set -euo pipefail

REPO_DIR="${1:-.}"
GPG_KEY_ID="${GPG_KEY_ID:-}"
RESIGN_LIST="${RESIGN_LIST:-}"

if ! command -v createrepo_c &>/dev/null; then
    dnf install -y -q createrepo_c
fi
if [ -n "$GPG_KEY_ID" ] && ! command -v rpmsign &>/dev/null; then
    dnf install -y -q rpm-sign
fi

if [ ! -d "$REPO_DIR/packages" ] || [ -z "$(ls -A "$REPO_DIR"/packages/*.rpm 2>/dev/null)" ]; then
    echo "ERROR: No .rpm packages found in ${REPO_DIR}/packages/" >&2
    exit 1
fi

# Packages are signed before the metadata is built, because createrepo_c records
# each package's checksum and a signature changes the file. Signing afterwards
# would produce an index that no longer matches what it indexes.
if [ -n "$GPG_KEY_ID" ]; then
    to_sign=()
    if [ -n "$RESIGN_LIST" ]; then
        if [ ! -f "$RESIGN_LIST" ]; then
            echo "ERROR: RESIGN_LIST names no file: ${RESIGN_LIST}" >&2
            exit 1
        fi
        while read -r name || [ -n "$name" ]; do
            [ -n "$name" ] || continue
            if [ ! -f "${REPO_DIR}/packages/${name}" ]; then
                echo "ERROR: ${RESIGN_LIST} names ${name}, which is not in ${REPO_DIR}/packages/" >&2
                exit 1
            fi
            to_sign+=("${REPO_DIR}/packages/${name}")
        done < "$RESIGN_LIST"
    else
        to_sign=("$REPO_DIR"/packages/*.rpm)
    fi

    if [ "${#to_sign[@]}" -eq 0 ]; then
        echo "Nothing to sign: every .rpm here was signed by an earlier run"
    else
        # rpm 4.20+ and 6.0 take the key through %_openpgp_sign_id and invoke gpg
        # themselves; the older %__gpg_sign_cmd override no longer works in rpm 6.0.
        # Defining both keeps this working across that split without branching on
        # the rpm version.
        rpmsign --resign \
            --define "_gpg_name $GPG_KEY_ID" \
            --define "_openpgp_sign gpg" \
            --define "_openpgp_sign_id $GPG_KEY_ID" \
            "${to_sign[@]}"
        echo "Signed ${#to_sign[@]} packages with $GPG_KEY_ID"
    fi
fi

createrepo_c "$REPO_DIR/packages"

if [ -n "$GPG_KEY_ID" ]; then
    rm -f "$REPO_DIR/packages/repodata/repomd.xml.asc"
    gpg --batch --yes --local-user "$GPG_KEY_ID" --detach-sign --armor \
        --output "$REPO_DIR/packages/repodata/repomd.xml.asc" \
        "$REPO_DIR/packages/repodata/repomd.xml"
    echo "Signed repomd.xml with $GPG_KEY_ID"
else
    echo "GPG_KEY_ID unset: repository is UNSIGNED (dnf needs gpgcheck=0)"
fi

echo "=== RPM Repository Generated ==="
ls -la "$REPO_DIR/packages/repodata/"
