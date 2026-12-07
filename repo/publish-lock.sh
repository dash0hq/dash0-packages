#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Serialise publish runs against one another with a leased lock in DynamoDB.
#
# Usage: publish-lock.sh acquire|extend|release
#        source repo/publish-lock.sh
#
# Environment:
#   LOCK_TABLE   required; the DynamoDB table that serialises publishes
#   AWS_REGION   required
#   LOCK_ID      optional; the lock's hash key, default "publish"
#   LOCK_HOLDER  optional; who to report as holding it, default the GitHub run
#                or user@host:pid
#   LOCK_LEASE   optional; lease length in seconds, default 900
#
# Sourcing defines publish_lock_acquire, publish_lock_extend and
# publish_lock_release and takes no action, so a script holding the lock for
# the length of its own run and a workflow holding it across several steps use
# the same code.
#
# Both extend and release are conditional on Holder, so a caller that acquires
# in one step and releases in another has to present the same LOCK_HOLDER. The
# default derives from GITHUB_RUN_ID, which is the same in every step of one
# job, so a workflow gets that without doing anything.
#
# S3 has no operation that writes several objects as one indivisible change,
# and a publish run writes many. The upload ordering in publish-repo.sh makes
# one publish run safe for a client reading partway through, and does nothing
# for two publish runs: if the second uploads its metadata between the first
# one's packages and the first one's metadata, both followed the ordering and
# the repository still ends up with an index and a pool that disagree.
#
# Stopping that needs a test and a write that no other caller can interleave
# with, which plain PutObject is not. A conditional write is exactly that, and
# DynamoDB evaluates the ExpiresAt comparison the lease needs on the server.
#
# The lease is what stops a run that died holding the lock from blocking every
# later one. Nothing needs deleting by hand: once ExpiresAt passes, the next
# acquire reclaims it through the same conditional write.
#
# Calls exit rather than return on every error path, so that a caller which
# forgot to set -e still stops. That makes it fatal to source into an
# interactive shell, which is why it is only ever sourced by a script.

: "${LOCK_TABLE:?LOCK_TABLE is required}"
: "${AWS_REGION:?AWS_REGION is required}"

LOCK_ID="${LOCK_ID:-publish}"
LOCK_LEASE="${LOCK_LEASE:-900}"
if [ -z "${LOCK_HOLDER:-}" ]; then
    if [ -n "${GITHUB_RUN_ID:-}" ]; then
        LOCK_HOLDER="${GITHUB_REPOSITORY:-unknown} run ${GITHUB_RUN_ID} attempt ${GITHUB_RUN_ATTEMPT:-1}"
    else
        LOCK_HOLDER="$(id -un)@$(uname -n) pid $$"
    fi
fi
LOCK_HOLDER="${LOCK_HOLDER//[\"\\]/}"
LOCK_ID="${LOCK_ID//[\"\\]/}"

LOCK_KEY=$(printf '{"LockID":{"S":"%s"}}' "$LOCK_ID")
LOCK_ME=$(printf '{":me":{"S":"%s"}}' "$LOCK_HOLDER")

lock_log() { echo "[publish-lock] $*" >&2; }

publish_lock_acquire() {
    local now error held
    now=$(date +%s)
    if error=$(aws dynamodb put-item --table-name "$LOCK_TABLE" \
            --item "$(printf '{"LockID":{"S":"%s"},"ExpiresAt":{"N":"%s"},"Holder":{"S":"%s"}}' \
                "$LOCK_ID" "$((now + LOCK_LEASE))" "$LOCK_HOLDER")" \
            --condition-expression 'attribute_not_exists(LockID) OR ExpiresAt < :now' \
            --expression-attribute-values "$(printf '{":now":{"N":"%s"}}' "$now")" \
            2>&1 >/dev/null); then
        lock_log "took the publish lock as ${LOCK_HOLDER}, leased for ${LOCK_LEASE}s"
        return 0
    fi

    if [[ "$error" == *ConditionalCheckFailedException* ]]; then
        held=$(aws dynamodb get-item --table-name "$LOCK_TABLE" --key "$LOCK_KEY" \
            --query 'Item.[Holder.S,ExpiresAt.N]' --output text 2>/dev/null) || held=""
        echo "ERROR: another publish holds ${LOCK_ID} in ${LOCK_TABLE}" >&2
        echo "holder and lease expiry in unix seconds: ${held:-could not be read}" >&2
        echo "It is now $(date +%s). Nothing needs deleting: once that expiry" >&2
        echo "passes, the next run reclaims the lock by the same conditional write." >&2
    else
        echo "ERROR: could not take the publish lock in ${LOCK_TABLE}" >&2
        echo "$error" >&2
    fi
    exit 1
}

publish_lock_extend() {
    local now error
    now=$(date +%s)
    if error=$(aws dynamodb update-item --table-name "$LOCK_TABLE" --key "$LOCK_KEY" \
            --update-expression 'SET ExpiresAt = :new' \
            --condition-expression 'Holder = :me' \
            --expression-attribute-values "$(printf '{":new":{"N":"%s"},":me":{"S":"%s"}}' \
                "$((now + LOCK_LEASE))" "$LOCK_HOLDER")" 2>&1 >/dev/null); then
        lock_log "extended the lease to ${LOCK_LEASE}s from now"
        return 0
    fi

    if [[ "$error" == *ConditionalCheckFailedException* ]]; then
        echo "ERROR: lost the publish lock partway through; another run holds it now" >&2
    else
        echo "ERROR: could not extend the publish lock in ${LOCK_TABLE}" >&2
        echo "The lock may still be held by this run as ${LOCK_HOLDER}." >&2
        echo "$error" >&2
    fi
    echo "Nothing further is uploaded and no invalidation is issued." >&2
    exit 1
}

publish_lock_release() {
    local error
    if error=$(aws dynamodb delete-item --table-name "$LOCK_TABLE" --key "$LOCK_KEY" \
            --condition-expression "Holder = :me" \
            --expression-attribute-values "$LOCK_ME" 2>&1 >/dev/null); then
        lock_log "released the publish lock"
    elif [[ "$error" == *ConditionalCheckFailedException* ]]; then
        lock_log "WARNING: did not release the publish lock; it is no longer held by this run"
    else
        lock_log "WARNING: could not release the publish lock, and it may still be held"
        lock_log "WARNING: as ${LOCK_HOLDER} until its lease of ${LOCK_LEASE}s expires"
        echo "$error" >&2
    fi
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    set -euo pipefail
    case "${1:-}" in
        acquire) publish_lock_acquire ;;
        extend)  publish_lock_extend ;;
        release) publish_lock_release ;;
        *)
            echo "usage: publish-lock.sh acquire|extend|release" >&2
            exit 1
            ;;
    esac
fi
