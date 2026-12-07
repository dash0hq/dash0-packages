#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Make the production signing key usable by stock gpg and rpmsign, by importing
# the certificate from the key ceremony and presenting the KMS key behind its
# signing subkey as an OpenPGP smartcard.
#
# Usage: kms-gpg-setup.sh
# Environment:
#   KMS_KEY_ID   required; the KMS key id or ARN of the signing key
#   AWS_REGION   required; the key's region
#   CERT_FILE    optional; defaults to repo/keys/dash0.asc
#   FPR_FILE     optional; defaults to repo/keys/EXPECTED_FPR
#
# FPR_FILE holds the fingerprint of every primary key this repository trusts,
# one per line, in any case, with blank lines and anything after a # ignored.
# It holds more than one only during a rotation overlap, when CERT_FILE carries
# both the outgoing and the incoming certificate so that a host which knows
# either one keeps working.
#
# Writes a gpg key specification to stdout on the last line, and nothing else
# there, so a caller can do: KEY=$(repo/kms-gpg-setup.sh | tail -1)
# That is the value to pass as GPG_KEY_ID to generate-apt-repo.sh and
# generate-rpm-repo.sh, which hand it to gpg as --local-user and to rpmsign as
# both _gpg_name and _openpgp_sign_id.
#
# The value is the signing subkey's fingerprint with an exclamation mark
# appended, and callers must not append another. The suffix is what makes gpg
# use that exact subkey. Without it gpg reads the fingerprint as naming the
# whole certificate and calculates which signing subkey to use, which answers
# with a different subkey as soon as the certificate carries more than one.
#
# Exits non-zero without producing a signature unless every one of these
# holds:
#
#   - CERT_FILE carries a certificate for every fingerprint in FPR_FILE
#   - some certificate in CERT_FILE carries a signing subkey that is not
#     expired, revoked, disabled or invalid, and whose keygrip is the keygrip of
#     the key on the card; that subkey is the one it signs with
#   - the primary fingerprint of the certificate owning that subkey is one of
#     the fingerprints in FPR_FILE
#   - gpg reports that subkey as token-backed and that certificate's primary
#     secret key as unavailable
#   - a signature made on the card verifies against CERT_FILE alone
#
# Leaves the certificate to publish at build/kms-gpg/public.asc, copied from
# CERT_FILE, and the primary fingerprint of the certificate it signs with at
# build/kms-gpg/primary.fpr, so that no caller has to parse FPR_FILE a second
# time to learn which of the trusted keys this run used.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CERT_FILE="${CERT_FILE:-${SCRIPT_DIR}/keys/dash0.asc}"
FPR_FILE="${FPR_FILE:-${SCRIPT_DIR}/keys/EXPECTED_FPR}"

if [ ! -f "$CERT_FILE" ]; then
    echo "ERROR: certificate not found: ${CERT_FILE}" >&2
    exit 1
fi

if ! TRUSTED_FPR_LIST="$(FPR_FILE="$FPR_FILE" bash "${SCRIPT_DIR}/trusted-fingerprints.sh")"; then
    exit 1
fi

mapfile -t TRUSTED_FPRS <<< "$TRUSTED_FPR_LIST"

source "${SCRIPT_DIR}/kms-gpg-bridge.sh"

log "importing ${CERT_FILE}"
if ! gpg --batch --quiet --import "$CERT_FILE" > "${WORK}/import.log" 2>&1; then
    echo "ERROR: could not import ${CERT_FILE}" >&2
    cat "${WORK}/import.log" >&2
    exit 1
fi
cat "${WORK}/import.log" >&2

for fpr in "${TRUSTED_FPRS[@]}"; do
    if ! gpg --list-keys --with-colons "$fpr" > /dev/null 2> "${WORK}/listing.err"; then
        echo "ERROR: ${CERT_FILE} does not contain the trusted key ${fpr}" >&2
        cat "${WORK}/listing.err" >&2
        echo "--- what was imported instead ---" >&2
        gpg --list-keys >&2 || true
        exit 1
    fi
done
log "${CERT_FILE} carries every certificate ${FPR_FILE} trusts"

if ! gpg --list-keys --with-colons --with-keygrip \
        > "${WORK}/listing.txt" 2> "${WORK}/listing.err"; then
    echo "ERROR: could not list the keyring after importing ${CERT_FILE}" >&2
    cat "${WORK}/listing.err" >&2
    exit 1
fi

SUBKEY_LINES="$(awk -F: '
    /^pub:/ { primary = ""; want = 0 }
    /^sub:/ { want = ($12 ~ /s/ && $2 !~ /[erid]/); fpr = "" }
    /^fpr:/ { if (primary == "") primary = $10; else if (want) fpr = $10 }
    /^grp:/ { if (want && fpr != "") { print primary, fpr, $10; fpr = ""; want = 0 } }
' "${WORK}/listing.txt")"

if [ -z "$SUBKEY_LINES" ]; then
    echo "ERROR: ${CERT_FILE} has no usable signing subkey" >&2
    echo "A subkey that is expired, revoked, disabled or invalid is not used." >&2
    cat "${WORK}/listing.txt" >&2
    exit 1
fi

CARD_LINE="$(awk -v grip="$KEYGRIP" '$3 == grip { print; exit }' <<< "$SUBKEY_LINES")"

if [ -z "$CARD_LINE" ]; then
    echo "ERROR: the key on the card is not a usable signing subkey of any" >&2
    echo "certificate in ${CERT_FILE}" >&2
    echo "keygrip on the card: ${KEYGRIP}" >&2
    if grep -q "^grp:::::::::${KEYGRIP}:" "${WORK}/listing.txt"; then
        echo "That keygrip is in the certificate, so KMS_KEY_ID names a key it" >&2
        echo "contains, but that key is expired, revoked, disabled or not a" >&2
        echo "signing key." >&2
    fi
    echo "usable signing subkeys, as primary fingerprint, subkey fingerprint, keygrip:" >&2
    printf '%s\n' "$SUBKEY_LINES" >&2
    exit 1
fi

PRIMARY_FPR="$(awk '{ print $1 }' <<< "$CARD_LINE")"
SUBKEY_FPR="$(awk '{ print $2 }' <<< "$CARD_LINE")"

if ! printf '%s\n' "${TRUSTED_FPRS[@]}" | grep -qxF "$PRIMARY_FPR"; then
    echo "ERROR: the key on the card belongs to certificate ${PRIMARY_FPR}," >&2
    echo "which ${FPR_FILE} does not list as trusted. It lists:" >&2
    printf '%s\n' "${TRUSTED_FPRS[@]}" >&2
    exit 1
fi
log "signing subkey ${SUBKEY_FPR} of trusted certificate ${PRIMARY_FPR} is the key on the card"

if ! gpg --batch --card-status > "${WORK}/card-status-after-import.txt" 2>&1; then
    echo "ERROR: gpg --card-status failed after the import" >&2
    cat "${WORK}/card-status-after-import.txt" >&2
    exit 1
fi
cat "${WORK}/card-status-after-import.txt" >&2

gpg --list-secret-keys "$PRIMARY_FPR" > "${WORK}/secret-listing.txt" 2>&1 || true
cat "${WORK}/secret-listing.txt" >&2

if ! grep -q 'ssb>' "${WORK}/secret-listing.txt"; then
    echo "ERROR: the signing subkey of ${PRIMARY_FPR} is not token-backed" >&2
    echo "gpg did not attach the card to the imported subkey." >&2
    exit 1
fi

if ! grep -q 'sec#' "${WORK}/secret-listing.txt"; then
    echo "ERROR: the certifying key of ${PRIMARY_FPR} is reachable from here" >&2
    echo "Only the signing key belongs in this environment." >&2
    exit 1
fi
log "signing subkey is on the card and the certifying key is not reachable"

echo "kms-gpg round trip" > "${WORK}/probe.txt"

if ! gpg --batch --yes --local-user "${SUBKEY_FPR}!" --detach-sign --armor \
        --output "${WORK}/probe.asc" "${WORK}/probe.txt" >&2 2>&1; then
    echo "ERROR: test signature failed" >&2
    exit 1
fi

VERIFY_HOME="${WORK}/verify-gnupg"
rm -rf "$VERIFY_HOME"
mkdir -p "$VERIFY_HOME"
chmod 700 "$VERIFY_HOME"

if ! GNUPGHOME="$VERIFY_HOME" gpg --batch --quiet --import "$CERT_FILE" >&2 2>&1; then
    echo "ERROR: could not import ${CERT_FILE} into a fresh keyring" >&2
    exit 1
fi

if ! GNUPGHOME="$VERIFY_HOME" gpg --batch --verify \
        "${WORK}/probe.asc" "${WORK}/probe.txt" >&2 2>&1; then
    echo "ERROR: test signature does not verify against ${CERT_FILE}" >&2
    exit 1
fi
log "test signature produced on the card and verified against ${CERT_FILE}"

cp "$CERT_FILE" "${WORK}/public.asc"
log "public certificate staged at ${WORK}/public.asc"

printf '%s\n' "$PRIMARY_FPR" > "${WORK}/primary.fpr"
log "signing certificate fingerprint recorded at ${WORK}/primary.fpr"

echo "${SUBKEY_FPR}!"
