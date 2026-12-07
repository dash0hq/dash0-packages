#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Bring the published pool into a staging directory, then add this run's build
# to it without overwriting anything already published.
#
# Usage: merge-published-pool.sh <staging_dir> <build_dir>
# Needs: aws, dpkg-deb, dpkg and rpm on PATH
# Exits non-zero, having written nothing to the bucket, when a package this run
# built does not sort above every already-published package of the same name and
# architecture, since both indexes now list every version and apt and dnf resolve
# a bare name to the highest-sorting one rather than the most recently published.
# Environment:
#   BUCKET         required; the origin bucket
#   AWS_REGION     required
#   NEW_RPM_LIST   optional; where to record the .rpm filenames this run adds,
#                  relative to the working directory, default build/new-rpms.txt
#   PUBLISH_LOCK_HELD optional; set to 1 when the caller already holds the
#                  publish lock, which makes this script extend the lease after
#                  each fetch instead of leaving it untouched for as long as
#                  the whole fetch takes. Unset, no lock is touched.
#   LOCK_TABLE, LOCK_ID, LOCK_HOLDER, LOCK_LEASE: see publish-lock.sh, required
#                  when PUBLISH_LOCK_HELD is set
#
# <build_dir> holds this run's .deb and .rpm files, flat, as
# actions/download-artifact leaves them. <staging_dir> is laid out as the
# published repository, so packages land in <staging_dir>/apt/pool and
# <staging_dir>/rpm/packages, where generate-apt-repo.sh and
# generate-rpm-repo.sh then index them.
#
# --- why a published package is never written again --------------------------
#
# Package objects carry an immutable cache header, set in publish-repo.sh, and
# a rebuild of an unchanged component does not reproduce its bytes. A .deb
# embeds its own build time. Re-signing an .rpm rewrites the signature header,
# which changes the file even when the signature itself is deterministic.
#
# So uploading a rebuilt copy over a published one leaves the CDN serving the
# bytes it cached for a year and the origin holding different bytes, while the
# index vouches for the checksum of exactly one of them. Which one a given
# customer gets depends on which edge they reach.
#
# This script makes that impossible rather than guarding against it: for a
# filename already in the published pool, the published bytes win and this
# run's rebuilt copy is discarded. A new version of a component is a new
# filename, because the version is part of the name, so it lands at a path
# nothing has cached.
#
# Generating the indexes over the merged directory fixes a second thing at the
# same time. The index used to be built from this run's packages alone while
# the pool was never pruned, so every earlier version was still an object in
# the bucket that no index listed, and a customer could neither pin a version
# nor roll back to one. Indexing the union lists them all.
#
# --- which version a client gets ---------------------------------------------
#
# Indexing the union makes apt and dnf choose the highest-sorting version
# rather than the most recently published one; a +git.<hash> version does not
# order by publish time; so this script exits non-zero rather than publish a
# build no client would install; each format is compared with its own algorithm
# because dpkg and rpm disagree about which of two such hashes is greater.
#
# --- the lock ----------------------------------------------------------------
#
# Takes no lock, and must not be run without one. Reading the published pool
# here and writing it in publish-repo.sh are two halves of one critical
# section: two runs that both read the pool before either writes would each
# generate an index describing its own packages and not the other's, and the
# second index uploaded wins with --delete. The packages of the first run would
# stay in the bucket, listed by nothing, and no later run would repair it,
# because a later run finds them already present and adds nothing for them.
#
# The caller holds the publish lock across this script and publish-repo.sh.
# See publish-lock.sh.

set -euo pipefail

STAGING="${1:?usage: merge-published-pool.sh <staging_dir> <build_dir>}"
BUILD="${2:?usage: merge-published-pool.sh <staging_dir> <build_dir>}"
: "${BUCKET:?BUCKET is required}"
: "${AWS_REGION:?AWS_REGION is required}"

NEW_RPM_LIST="${NEW_RPM_LIST:-build/new-rpms.txt}"

if [ "${PUBLISH_LOCK_HELD:-}" = "1" ]; then
    SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    source "${SCRIPT_DIR}/publish-lock.sh"
else
    publish_lock_extend() { :; }
fi

log() { echo "[merge-pool] $*" >&2; }

if [ ! -d "$BUILD" ]; then
    echo "ERROR: build directory not found: ${BUILD}" >&2
    exit 1
fi

shopt -s nullglob
BUILT=("$BUILD"/*.deb "$BUILD"/*.rpm)
shopt -u nullglob

if [ "${#BUILT[@]}" -eq 0 ]; then
    echo "ERROR: ${BUILD} holds no .deb and no .rpm" >&2
    exit 1
fi

mkdir -p "${STAGING}/apt/pool" "${STAGING}/rpm/packages" "$(dirname "$NEW_RPM_LIST")"

log "fetching the published .deb pool from s3://${BUCKET}/apt/pool"
aws s3 sync "s3://${BUCKET}/apt/pool" "${STAGING}/apt/pool" --no-progress
publish_lock_extend

log "fetching the published .rpm pool from s3://${BUCKET}/rpm/packages"
aws s3 sync "s3://${BUCKET}/rpm/packages" "${STAGING}/rpm/packages" \
    --exclude "repodata/*" --no-progress
publish_lock_extend

# An --exclude only stops the download. A previous run's repodata left here
# would be regenerated anyway, so removing it keeps the staging directory
# honest about what has been generated so far.
rm -rf "${STAGING}/rpm/packages/repodata"

copy_packages_not_already_published() {
    local source_dir="$1" pattern="$2" target_dir="$3"
    local added=0 kept=0 file base
    shopt -s nullglob
    for file in "${source_dir}"/${pattern}; do
        base="$(basename "$file")"
        if [ -e "${target_dir}/${base}" ]; then
            kept=$((kept + 1))
            continue
        fi
        cp "$file" "${target_dir}/${base}"
        added=$((added + 1))
        printf '%s\n' "$base"
    done
    shopt -u nullglob
    log "${target_dir}: ${added} added by this run, ${kept} already published"
}

NEW_DEBS=$(copy_packages_not_already_published "$BUILD" '*.deb' "${STAGING}/apt/pool")
copy_packages_not_already_published "$BUILD" '*.rpm' "${STAGING}/rpm/packages" > "$NEW_RPM_LIST"

NEW_DEB_COUNT=$(printf '%s' "$NEW_DEBS" | grep -c . || true)
NEW_RPM_COUNT=$(grep -c . "$NEW_RPM_LIST" || true)
log "${NEW_RPM_COUNT} new .rpm to sign, listed in ${NEW_RPM_LIST}"

if [ "$NEW_DEB_COUNT" -eq 0 ] && [ "$NEW_RPM_COUNT" -eq 0 ]; then
    log "WARNING: every package this run built is already published, so publishing"
    log "WARNING: now ships nothing. A package object is keyed on its filename and"
    log "WARNING: the version is part of that name, so a change that did not raise"
    log "WARNING: release.txt or revision.txt cannot reach a host."
    if [ -n "${GITHUB_ACTIONS:-}" ]; then
        echo "::warning title=This publish ships nothing::every package this run built is" \
             "already published; raise release.txt or revision.txt to ship a change"
    fi
fi

for file in "${BUILT[@]}"; do
    case "$file" in
        *.deb) target="${STAGING}/apt/pool/$(basename "$file")" ;;
        *) target="${STAGING}/rpm/packages/$(basename "$file")" ;;
    esac
    if [ ! -e "$target" ]; then
        echo "ERROR: ${file} reached neither the published pool nor the staging pool" >&2
        exit 1
    fi
done

log "every package this run built is accounted for in ${STAGING}"

catalogue_of() {
    local directory="$1" pattern="$2" file base fields
    shopt -s nullglob
    for file in "${directory}"/${pattern}; do
        base="$(basename "$file")"
        case "$file" in
            *.deb) fields=$(dpkg-deb -f "$file" Package Version Architecture | awk \
                '/^Package:/{n=$2} /^Version:/{v=$2} /^Architecture:/{a=$2} END{print n, v, a}') ;;
            *) fields=$(rpm -qp --nosignature --qf '%{NAME} %{VERSION}-%{RELEASE} %{ARCH}' \
                "$file" 2>/dev/null) ;;
        esac
        if [ "$(printf '%s\n' "$fields" | wc -w)" -ne 3 ]; then
            echo "ERROR: could not read the name, version and architecture of ${file}" >&2
            exit 1
        fi
        printf '%s %s\n' "$fields" "$base"
    done
    shopt -u nullglob
}

version_sorts_above() {
    local format="$1" candidate="$2" published="$3"
    if [ "$format" = deb ]; then
        dpkg --compare-versions "$candidate" gt "$published"
    else
        [ "$(rpm --eval "%{lua:print(rpm.vercmp('${candidate}','${published}'))}")" = "1" ]
    fi
}

report_additions_that_do_not_sort_highest() {
    local format="$1" catalogue="$2" added="$3"
    local base name version arch refused=0
    local other_name other_version other_arch other_base
    while IFS= read -r base; do
        [ -n "$base" ] || continue
        read -r name version arch <<< "$(awk -v b="$base" '$4 == b {print $1, $2, $3}' <<< "$catalogue")"
        while read -r other_name other_version other_arch other_base; do
            [ "$other_name" = "$name" ] && [ "$other_arch" = "$arch" ] || continue
            [ "$other_base" != "$base" ] || continue
            if ! version_sorts_above "$format" "$version" "$other_version"; then
                echo "ERROR: ${base} is not the build a client would install by default" >&2
                echo "  ${name} ${version} (${arch}) does not sort above the already" >&2
                echo "  published ${other_version}, in ${other_base}" >&2
                refused=1
            fi
        done <<< "$catalogue"
    done <<< "$added"
    return "$refused"
}

NEW_RPMS=$(cat "$NEW_RPM_LIST")
REFUSED=0

if [ -n "$NEW_DEBS" ]; then
    DEB_CATALOGUE=$(catalogue_of "${STAGING}/apt/pool" '*.deb')
    report_additions_that_do_not_sort_highest deb "$DEB_CATALOGUE" "$NEW_DEBS" || REFUSED=1
fi

if [ -n "$NEW_RPMS" ]; then
    RPM_CATALOGUE=$(catalogue_of "${STAGING}/rpm/packages" '*.rpm')
    report_additions_that_do_not_sort_highest rpm "$RPM_CATALOGUE" "$NEW_RPMS" || REFUSED=1
fi

if [ "$REFUSED" -ne 0 ]; then
    echo "Both indexes now list every published version, so apt and dnf choose the" >&2
    echo "highest-sorting version rather than the most recently published one. The" >&2
    echo "upstream version in release.txt is what has to sort above every published" >&2
    echo "one: the packaging revision in revision.txt is compared only once the" >&2
    echo "upstream versions are equal, so raising it cannot rescue this." >&2
    echo "Every format above was checked, because dpkg and rpm do not always agree" >&2
    echo "on which of two versions is the greater." >&2
    exit 1
fi

log "every package this run adds sorts above every published build of the same name"
