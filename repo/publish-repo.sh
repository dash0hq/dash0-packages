#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Publish a generated APT and/or YUM repository to S3 and invalidate the CDN.
#
# Usage: publish-repo.sh <staging_dir>
# Environment:
#   BUCKET            required; the origin bucket
#   DISTRIBUTION_ID   required; the CloudFront distribution to invalidate
#   AWS_REGION        required
#   PUBLISH_LOCK_HELD optional; set to 1 when the caller already holds the
#                     publish lock and will release it itself
#   LOCK_TABLE, LOCK_ID, LOCK_HOLDER, LOCK_LEASE: see publish-lock.sh
#
# With PUBLISH_LOCK_HELD unset this takes the publish lock for the length of
# its own run, which is what a person publishing from a laptop wants. The
# workflow sets it, because under append-only publishing the critical section
# starts earlier: fetching the published pool and generating the indexes both
# read the bucket, so they have to be inside the same lock as the uploads.
# See merge-published-pool.sh.
#
# <staging_dir> is laid out exactly as the published repository:
#
#   apt/dists/... apt/pool/...
#   rpm/packages/... rpm/packages/repodata/...
#   dash0.asc
#
# Its two pool directories have to hold the published pool as well as this
# run's build, and merge-published-pool.sh is what puts the published pool
# there. This script uploads what it is given and checks nothing about it, so
# a staging directory built from one run's packages alone overwrites every
# published object of the same filename, and replaces the index with one
# naming that run's packages and nothing else: the apt/dists upload below
# carries --delete, and repomd.xml keeps one fixed name whatever it lists,
# so it is overwritten either way. That holds for a person publishing
# by hand exactly as it held for the workflow before merge-published-pool.sh
# existed.
#
# --- ordering ----------------------------------------------------------------
#
# Upload order is the whole correctness argument here, because a client can
# fetch at any point during a publish and must never see an index that does not
# describe its own contents.
#
#   1. packages and by-hash indexes  -- immutable, new paths, invisible until
#                                       something points at them
#   2. the mutable metadata          -- Release/InRelease/repomd.xml, the
#                                       pointers that make step 1 reachable
#
# Reversing this is the classic hash-mismatch window: metadata naming files
# that are not uploaded yet. Doing it in this order means the worst case is a
# client briefly seeing the *previous* repository, which is consistent and
# installable.
#
# --- caching -----------------------------------------------------------------
#
# The cache policy in Terraform is deliberately "honour the origin" with
# min_ttl 0, so these headers are not a nicety: they are the only thing
# deciding how long a client can be served stale metadata. Setting nothing here
# means everything inherits default_ttl and mutable metadata goes stale for as
# long as a package does.

set -euo pipefail

STAGING="${1:?usage: publish-repo.sh <staging_dir>}"
: "${BUCKET:?BUCKET is required}"
: "${DISTRIBUTION_ID:?DISTRIBUTION_ID is required}"
: "${AWS_REGION:?AWS_REGION is required}"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "${SCRIPT_DIR}/publish-lock.sh"

IMMUTABLE="public, max-age=31536000, immutable"
# Sixty seconds, not zero. Zero would make every apt-get update a full origin
# fetch; a minute is short enough that a publish is visible promptly and long
# enough that the CDN absorbs a crowd.
MUTABLE="public, max-age=60, must-revalidate"

log() { echo "[publish] $*" >&2; }

cd "$STAGING"

if [ "${PUBLISH_LOCK_HELD:-}" = "1" ]; then
    log "using the publish lock the caller already holds as ${LOCK_HOLDER}"
    publish_lock_extend
else
    publish_lock_acquire
    trap '
        STATUS=$?
        publish_lock_release
        exit "$STATUS"
    ' EXIT
fi

# --- step 1: immutable content ----------------------------------------------

if [ -d apt/pool ]; then
    log "uploading .deb packages"
    aws s3 sync apt/pool "s3://${BUCKET}/apt/pool" \
        --cache-control "$IMMUTABLE" --no-progress
fi

if [ -d apt/dists ]; then
    log "uploading by-hash indexes"
    # by-hash first, and separately, because Release names these by content
    # hash. They have to exist before Release is readable or a client following
    # Acquire-By-Hash gets a 404 on an index the signature vouches for.
    find apt/dists -type d -name by-hash | while read -r dir; do
        aws s3 sync "$dir" "s3://${BUCKET}/${dir}" \
            --cache-control "$IMMUTABLE" --no-progress
    done
fi

publish_lock_extend

if [ -d rpm/packages ]; then
    log "uploading .rpm packages"
    aws s3 sync rpm/packages "s3://${BUCKET}/rpm/packages" \
        --exclude "repodata/*" \
        --cache-control "$IMMUTABLE" --no-progress
fi

publish_lock_extend

# --- step 2: mutable metadata ------------------------------------------------

if [ -d apt/dists ]; then
    log "uploading APT indexes and Release"
    # --delete so an index for an architecture that no longer exists does not
    # linger and get served alongside a Release that does not mention it.
    aws s3 sync apt/dists "s3://${BUCKET}/apt/dists" \
        --exclude "*/by-hash/*" \
        --cache-control "$MUTABLE" --delete --no-progress
fi

if [ -d rpm/packages/repodata ]; then
    log "uploading repodata"
    # No --delete here, unlike apt/dists above: createrepo_c names each
    # metadata file after its own content hash, so deleting would strip the
    # files the repomd.xml an edge is still serving points at.
    aws s3 sync rpm/packages/repodata "s3://${BUCKET}/rpm/packages/repodata" \
        --cache-control "$MUTABLE" --no-progress
fi

# The public certificate. Mutable-cached because rotating it must not take a
# year to propagate, even though it changes about as often as never.
for certificate in dash0.asc dash0-archive-keyring.pgp; do
    if [ -f "$certificate" ]; then
        log "uploading ${certificate}"
        aws s3 cp "$certificate" "s3://${BUCKET}/${certificate}" \
            --cache-control "$MUTABLE" --no-progress
    fi
done

publish_lock_extend

# --- step 3: invalidate ------------------------------------------------------

# Only the mutable paths. Invalidating /* would evict every package too, which
# costs money, discards a warm cache for content that cannot have changed, and
# counts against the free invalidation-path allowance for no benefit.
log "invalidating mutable paths"
aws cloudfront create-invalidation \
    --distribution-id "$DISTRIBUTION_ID" \
    --paths \
        "/apt/dists/*" \
        "/rpm/packages/repodata/*" \
        "/dash0.asc" \
        "/dash0-archive-keyring.pgp" \
    --query 'Invalidation.{Id:Id,Status:Status}' --output table >&2

log "published to s3://${BUCKET}"
