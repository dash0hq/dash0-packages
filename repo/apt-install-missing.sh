#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Install whichever of the named Debian packages are not installed yet.
#
# Usage: apt-install-missing.sh LOG_PREFIX PACKAGE...
#
# Checked package by package, so that a runner image carrying some of them
# still gets the rest, and apt-get update runs only when something is missing.
# Uses sudo unless it already runs as root, so that it also works in a bare
# container that has no sudo.

set -euo pipefail

prefix="${1:?usage: apt-install-missing.sh LOG_PREFIX PACKAGE...}"
shift

for tool in dpkg-query apt-get; do
    if ! command -v "$tool" >/dev/null; then
        echo "ERROR: ${tool} not found; this host is not Debian-based" >&2
        exit 1
    fi
done

missing=()
for package in "$@"; do
    if ! dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q 'install ok installed'; then
        missing+=("$package")
    fi
done
if [ "${#missing[@]}" -eq 0 ]; then
    exit 0
fi

as_root=()
if [ "$(id -u)" -ne 0 ]; then
    if ! command -v sudo >/dev/null; then
        echo "ERROR: ${missing[*]} must be installed, and installing needs root or sudo" >&2
        exit 1
    fi
    as_root=(sudo)
fi

echo "[${prefix}] installing ${missing[*]}" >&2
"${as_root[@]}" apt-get update -qq
"${as_root[@]}" apt-get install -y -qq "${missing[@]}"
