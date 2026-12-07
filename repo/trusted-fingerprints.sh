#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FPR_FILE="${FPR_FILE:-${SCRIPT_DIR}/keys/EXPECTED_FPR}"

if [ ! -f "$FPR_FILE" ]; then
    echo "ERROR: expected fingerprint file not found: ${FPR_FILE}" >&2
    exit 1
fi

if [ ! -r "$FPR_FILE" ]; then
    echo "ERROR: expected fingerprint file cannot be read: ${FPR_FILE}" >&2
    exit 1
fi

mapfile -t TRUSTED_FPRS < <(
    sed 's/#.*//' "$FPR_FILE" \
        | tr -d '[:blank:]\r' \
        | tr '[:lower:]' '[:upper:]' \
        | grep -v '^$' || true
)

if [ "${#TRUSTED_FPRS[@]}" -eq 0 ]; then
    echo "ERROR: ${FPR_FILE} names no fingerprint" >&2
    exit 1
fi

for fpr in "${TRUSTED_FPRS[@]}"; do
    if [[ ! "$fpr" =~ ^[0-9A-F]{40}$ ]]; then
        echo "ERROR: ${FPR_FILE} has a line that is not 40 hexadecimal characters" >&2
        echo "read: ${fpr}" >&2
        exit 1
    fi
done

printf '%s\n' "${TRUSTED_FPRS[@]}"
