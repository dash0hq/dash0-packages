#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Present a KMS key to gpg as an OpenPGP smartcard. Sourced, never executed.
#
# Usage: source repo/kms-gpg-bridge.sh
# Environment:
#   KMS_KEY_ID   required; the KMS key id, ARN or alias
#   AWS_REGION   required; the key's region
#
# Sets REPO_ROOT, WORK, GNUPGHOME, XDG_CONFIG_HOME and KEYGRIP, and leaves a
# running gpg-agent whose scdaemon is backed by that KMS key. Everything it
# writes is under WORK, which it clears first.
#
# XDG_CONFIG_HOME is exported for the PKCS#11 provider and, because this file
# is sourced, stays set for the rest of the calling shell and every later step
# of the same job. A program that reads it afterwards resolves its
# configuration under WORK, finds nothing there, and falls back to its own
# built-in default rather than to the user's configuration.
#
# Calls exit on every error path rather than return, so that a caller which
# forgot to set -e still stops. That makes it fatal to source into an
# interactive shell, which is why it is only ever sourced by a script.
#
# Requires an x86_64 host, because pkcs11-provider.sh pins that build of the
# provider.
#
# --- how this works ----------------------------------------------------------
#
# Three pieces, stacked:
#
#   gpg  ->  gpg-agent  ->  gnupg-pkcs11-scd  ->  aws_kms_pkcs11.so  ->  KMS
#
# gnupg-pkcs11-scd replaces scdaemon and makes any PKCS#11 token look like a
# smartcard to GnuPG. aws-kms-pkcs11 is a PKCS#11 provider backed by KMS. The
# result is that gpg signs normally and never holds key material, because there
# is none to hold: KMS has no export operation for asymmetric private keys.
#
# What gpg ends up with is a *shadowed* private key -- a stub recording "the
# key with this keygrip lives on that token". It is not a secret and does not
# need protecting, which is why this script can rebuild it from nothing on
# every run.
#

: "${KMS_KEY_ID:?KMS_KEY_ID is required}"
: "${AWS_REGION:?AWS_REGION is required}"

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="${REPO_ROOT}/build/kms-gpg"
export GNUPGHOME="${WORK}/gnupg"

# The provider is fetched, verified and checked for missing libraries by
# pkcs11-provider.sh, which also pins it.
PKCS11_SO="${WORK}/aws_kms_pkcs11.so"

log() { echo "[kms-gpg] $*" >&2; }

rm -rf "$WORK"
mkdir -p "$WORK" "$GNUPGHOME"
chmod 700 "$GNUPGHOME"

# --- dependencies ------------------------------------------------------------

"${REPO_ROOT}/repo/apt-install-missing.sh" kms-gpg \
    gnupg gnupg-pkcs11-scd opensc libengine-pkcs11-openssl || exit 1

"${REPO_ROOT}/repo/pkcs11-provider.sh" "$PKCS11_SO" || exit 1

# --- the X.509 carrier certificate -------------------------------------------
#
# gnupg-pkcs11-scd will not expose a key that has no certificate on the token:
# it enumerates certificates and derives the key from each one, so a bare
# public key is invisible to it. The certificate is pure packaging -- nothing
# verifies it, nothing trusts it, and it is thrown away with the runner.
#
# It has to be built in two steps. The obvious one-liner,
# `openssl x509 -in self.pem -CA ... -force_pubkey kms.pub`, does not work:
# -force_pubkey replaces the public key, which invalidates the self-signature
# that `openssl x509` verifies *before* it will re-sign. Going through a CSR
# avoids that, because a CSR carries no signature to invalidate.

log "reading the KMS public key"
aws kms get-public-key --key-id "$KMS_KEY_ID" --region "$AWS_REGION" \
    --query PublicKey --output text | base64 -d > "${WORK}/kms.pub.der"
openssl rsa -pubin -inform DER -in "${WORK}/kms.pub.der" -outform PEM \
    -out "${WORK}/kms.pub.pem" 2>/dev/null

# A throwaway local key signs the certificate. The KMS key cannot sign it:
# that is the chicken-and-egg this step exists to break, since the whole point
# is that the certificate is what makes the KMS key reachable in the first
# place.
openssl req -x509 -newkey rsa:2048 -nodes -days 3650 \
    -keyout "${WORK}/throwaway.key" -out "${WORK}/throwaway.crt" \
    -subj "/CN=dash0-kms-carrier" 2>/dev/null

openssl req -new -key "${WORK}/throwaway.key" -out "${WORK}/carrier.csr" \
    -subj "/CN=dash0-kms-carrier" 2>/dev/null

openssl x509 -req -in "${WORK}/carrier.csr" \
    -signkey "${WORK}/throwaway.key" \
    -force_pubkey "${WORK}/kms.pub.pem" \
    -days 3650 -out "${WORK}/carrier.crt" 2>/dev/null

# Prove the swap took, rather than assuming it. If -force_pubkey silently did
# nothing, everything downstream would still "work" and would sign with the
# throwaway key -- producing a certificate that verifies locally and cannot be
# verified by anyone holding the real public key.
if ! diff -q \
    <(openssl x509 -in "${WORK}/carrier.crt" -noout -pubkey) \
    <(cat "${WORK}/kms.pub.pem") >/dev/null; then
    echo "ERROR: carrier certificate does not carry the KMS public key" >&2
    exit 1
fi
log "carrier certificate verified to hold the KMS public key"

# --- provider and agent configuration ----------------------------------------

# The provider reads $XDG_CONFIG_HOME/aws-kms-pkcs11/config.json before
# /etc/aws-kms-pkcs11/config.json, and falls back to $HOME/.config when
# XDG_CONFIG_HOME is unset. Pointing it under WORK keeps this run from
# overwriting a config.json the user already has.
export XDG_CONFIG_HOME="${WORK}/xdg"
mkdir -p "${XDG_CONFIG_HOME}/aws-kms-pkcs11"
cat > "${XDG_CONFIG_HOME}/aws-kms-pkcs11/config.json" <<EOF
{
  "slots": [
    {
      "label": "dash0-signing",
      "kms_key_id": "${KMS_KEY_ID}",
      "aws_region": "${AWS_REGION}",
      "certificate_path": "${WORK}/carrier.crt"
    }
  ]
}
EOF

cat > "${GNUPGHOME}/gnupg-pkcs11-scd.conf" <<EOF
providers kms
provider-kms-library ${PKCS11_SO}
EOF

cat > "${GNUPGHOME}/gpg-agent.conf" <<EOF
scdaemon-program $(command -v gnupg-pkcs11-scd)
# The card is remote and authenticated by the AWS credential chain, so there is
# no PIN to prompt for. Without loopback, gpg-agent tries to open a pinentry on
# a tty that does not exist on a runner and the whole thing hangs.
allow-loopback-pinentry
EOF

cat > "${GNUPGHOME}/gpg.conf" <<EOF
pinentry-mode loopback
EOF

gpgconf --kill gpg-agent >/dev/null 2>&1 || true
gpgconf --launch gpg-agent

# --- the keygrip -------------------------------------------------------------

log "asking gpg what is on the card"
if ! gpg --batch --card-status > "${WORK}/card-status.txt" 2>&1; then
    echo "ERROR: gpg --card-status failed; the PKCS#11 bridge is not working" >&2
    cat "${WORK}/card-status.txt" >&2
    echo "--- retrying with provider debug output ---" >&2
    AWS_KMS_PKCS11_DEBUG=1 gpg --batch --card-status >&2 2>&1 || true
    exit 1
fi
cat "${WORK}/card-status.txt" >&2

# Two ways of asking, because gnupg-pkcs11-scd is not a real card and does not
# populate every field a real one would.
#
# The agent's SCD LEARN is the authoritative source: the scdaemon answers it
# directly with a KEYPAIRINFO line per key, whose first field is the keygrip.
# `gpg --card-status --with-keygrip` is tried first only because it is the
# obvious thing to reach for and does work on some versions; when it comes back
# empty that is not an error, it is this provider being a shim.
KEYGRIP=$(gpg --batch --card-status --with-keygrip 2>/dev/null \
    | sed -n 's/.*[Kk]eygrip[^0-9A-Fa-f]*\([0-9A-Fa-f]\{40\}\).*/\1/p' \
    | head -1 | tr '[:lower:]' '[:upper:]') || true

if [ -z "$KEYGRIP" ]; then
    log "card-status carried no keygrip; asking the agent directly"
    gpg-connect-agent 'SCD LEARN' /bye > "${WORK}/scd-learn.txt" 2>&1 || true
    cat "${WORK}/scd-learn.txt" >&2
    # KEYPAIRINFO <keygrip> <keyid>, and the misspelled KEY-FRIEDNLY <keygrip>
    # <label> that gnupg-pkcs11-scd emits. Matching on a bare 40-hex field
    # rather than on either keyword keeps this working whichever it sends.
    KEYGRIP=$(sed -n 's/.*\b\([0-9A-Fa-f]\{40\}\)\b.*/\1/p' "${WORK}/scd-learn.txt" \
        | head -1 | tr '[:lower:]' '[:upper:]') || true
fi

if [ -z "$KEYGRIP" ]; then
    echo "ERROR: no keygrip found on the card" >&2
    echo "--- card status ---" >&2; cat "${WORK}/card-status.txt" >&2
    echo "--- scd learn ---" >&2; cat "${WORK}/scd-learn.txt" 2>/dev/null >&2 || true
    exit 1
fi
log "keygrip ${KEYGRIP}"
