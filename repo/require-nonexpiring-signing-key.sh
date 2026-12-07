#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Refuse a certificate in which any key a Dash0 package signature depends on
# carries an expiry.
#
# Usage: require-nonexpiring-signing-key.sh <certificate file>...
#
# That is every non-revoked signing subkey, and the primary key of every
# certificate in the file. The primary is checked whether or not it can sign:
# a signature verifies only while the subkey is valid and the primary that
# binds it is valid too, so an expiry on either one ends every signature the
# certificate makes. gpg writes a key's own capabilities in lower case and the
# certificate's aggregate capabilities in upper case, so the cSC of a
# certify-only primary carries no lower-case s and a capability test alone
# would skip it.
#
# A revoked key is skipped. It is never used to sign, and no key ceremony can
# repair a key that is already revoked.
#
# Exits non-zero rather than passing when the file is missing, unreadable,
# empty, not OpenPGP, or carries no signing-capable key at all. A guard that
# passes when it cannot read the file is worse than no guard.
#
# Why this exists: publishing a certificate makes its expiry permanent for
# every host that imports it.

set -euo pipefail

if [ "$#" -eq 0 ]; then
    echo "ERROR: no certificate given" >&2
    echo "usage: require-nonexpiring-signing-key.sh <certificate file>..." >&2
    exit 1
fi

if ! command -v gpg > /dev/null 2>&1; then
    echo "ERROR: gpg is not installed, so no certificate can be read" >&2
    exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

EXPIRING=""

for CERT_FILE in "$@"; do
    if [ ! -f "$CERT_FILE" ]; then
        echo "ERROR: certificate not found: ${CERT_FILE}" >&2
        exit 1
    fi

    if [ ! -r "$CERT_FILE" ]; then
        echo "ERROR: certificate is not readable: ${CERT_FILE}" >&2
        exit 1
    fi

    if [ ! -s "$CERT_FILE" ]; then
        echo "ERROR: certificate is empty: ${CERT_FILE}" >&2
        exit 1
    fi

    export GNUPGHOME="${WORK}/gnupg"
    rm -rf "$GNUPGHOME"
    mkdir -p "$GNUPGHOME"
    chmod 700 "$GNUPGHOME"

    if ! gpg --batch --quiet --no-autostart --import "$CERT_FILE" \
            > "${WORK}/import.log" 2>&1; then
        echo "ERROR: ${CERT_FILE} is not a readable OpenPGP certificate" >&2
        cat "${WORK}/import.log" >&2
        exit 1
    fi

    if ! gpg --batch --no-autostart --with-colons --fixed-list-mode --list-keys \
            > "${WORK}/listing.txt" 2> "${WORK}/listing.err"; then
        echo "ERROR: could not list what was imported from ${CERT_FILE}" >&2
        cat "${WORK}/listing.err" >&2
        exit 1
    fi

    if ! grep -q '^pub:' "${WORK}/listing.txt"; then
        echo "ERROR: ${CERT_FILE} carries no OpenPGP certificate" >&2
        cat "${WORK}/import.log" >&2
        exit 1
    fi

    CHECKED_KEYS="$(awk -F: '
        /^(pub|sub):/ {
            pending = 1
            kind = ($1 == "pub") ? "primary key" : "signing subkey"
            validity = $2
            expiry = $7
            caps = $12
            next
        }
        /^fpr:/ {
            if (pending) {
                pending = 0
                role = (caps ~ /s/) ? "signs" : "binds"
                if (validity != "r" && (kind == "primary key" || role == "signs")) {
                    print kind "\t" $10 "\t" (expiry == "" ? "never" : expiry) "\t" role
                }
            }
        }
    ' "${WORK}/listing.txt")"

    if ! awk -F'\t' '$4 == "signs" { found = 1 } END { exit !found }' <<< "$CHECKED_KEYS"; then
        echo "ERROR: ${CERT_FILE} carries no signing-capable key at all" >&2
        echo "There is nothing here for this check to pass on." >&2
        cat "${WORK}/listing.txt" >&2
        exit 1
    fi

    while IFS=$'\t' read -r KIND FPR EXPIRY ROLE; do
        if [ "$EXPIRY" = never ]; then
            echo "${CERT_FILE}: ${KIND} ${FPR} never expires"
            continue
        fi
        if [[ "$EXPIRY" =~ ^[0-9]+$ ]]; then
            WHEN="$(date -u -d "@${EXPIRY}" +%Y-%m-%d 2> /dev/null || echo "$EXPIRY")"
        else
            WHEN="$EXPIRY"
        fi
        if [ "$ROLE" = binds ]; then
            CARRIER=" (which binds the signing subkey)"
        else
            CARRIER=""
        fi
        EXPIRING+="  ${CERT_FILE}: ${KIND} ${FPR} expires ${WHEN}${CARRIER}"$'\n'
    done <<< "$CHECKED_KEYS"
done

if [ -n "$EXPIRING" ]; then
    {
        echo "ERROR: a key that Dash0 package signatures depend on carries an expiry."
        echo
        printf '%s' "$EXPIRING"
        echo
        echo "A signature verifies only while the signing subkey is valid and the primary"
        echo "key that binds it is valid too, so an expiry on either one ends it."
        echo
        echo "Publishing this certificate makes that expiry permanent for every host"
        echo "that imports it. rpm 4 never replaces an existing key store entry, and"
        echo "dnf never re-imports a key on either rpm version, so a refreshed"
        echo "certificate published later reaches no rpm host already in the field."
        echo "Removing the expiry after the first publish therefore costs a new"
        echo "primary key, a new fingerprint, a second line in repo/keys/EXPECTED_FPR"
        echo "and an overlap during which both certificates have to stay valid."
        echo
        echo "If nothing has been published from this certificate yet, the expiry"
        echo "is still free to remove, and the key ceremony that strips it has to"
        echo "run before the first publish."
        echo "Once the refreshed certificate is committed, this check passes and the"
        echo "publish can proceed."
    } >&2
    exit 1
fi

echo "no key that Dash0 package signatures depend on expires"
