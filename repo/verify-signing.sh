#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Prove the signed repositories are actually verified, and that tampering is
# refused.
#
# Usage: verify-signing.sh [arch]
#
# Everything runs in throwaway containers against a throwaway key, so this needs
# no signing infrastructure and touches nothing outside build/. The key is
# generated inside the container and dies with it.
#
# The positive cases matter less than the negative ones. A repository that
# installs is not evidence of anything: an unsigned repository installs too, and
# so does a signed one whose signature nobody checks. What has to be true is
# that a modified package or a modified index is *refused*, which is why each
# format tampers with each link in its trust chain and requires a failure.

set -euo pipefail

ARCH="${1:-$(uname -m)}"
case "$ARCH" in
    x86_64|amd64) ARCH=amd64; PLATFORM=linux/amd64 ;;
    aarch64|arm64) ARCH=arm64; PLATFORM=linux/arm64 ;;
    *) echo "unsupported arch: $ARCH" >&2; exit 1 ;;
esac

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PACKAGES_DIR="$REPO_ROOT/build/packages"
WORK="$REPO_ROOT/build/signing"

if [ -z "$(ls -A "$PACKAGES_DIR"/*.deb 2>/dev/null)" ]; then
    echo "ERROR: no packages in $PACKAGES_DIR; run 'make packages' first" >&2
    exit 1
fi

rm -rf "$WORK"
mkdir -p "$WORK"

pass=0
fail=0

DEB_IMAGES=(debian:12 ubuntu:24.04)
RPM_IMAGES=(fedora:41 amazonlinux:2023)

DEB_CHECKS=(
    "update-signed|ok|apt update accepts the signed repository"
    "install-signed|ok|apt installs from the signed repository"
    "tampered-index|refused|apt refuses a tampered Packages index"
    "tampered-package|refused|apt refuses a tampered .deb"
    "unsigned-refused|refused|apt refuses the repository once unsigned"
)
RPM_CHECKS=(
    "rpm-K|ok|rpm -K reports a good signature on every package"
    "repo-gpgcheck|ok|dnf verifies repomd.xml with repo_gpgcheck=1"
    "install-signed|ok|dnf installs from the signed repository"
    "tampered-repomd|refused|dnf refuses a tampered repomd.xml"
    "tampered-package|refused|rpm refuses a tampered package"
    "unsigned-package|refused|dnf refuses an unsigned package with gpgcheck=1"
)

EXPECTED=$(( ${#DEB_IMAGES[@]} * ${#DEB_CHECKS[@]} + ${#RPM_IMAGES[@]} * ${#RPM_CHECKS[@]} ))

check() { # check <description> <expected: ok|refused> <actual exit code>
    local what="$1" expect="$2" code="$3"
    if { [ "$expect" = ok ] && [ "$code" -eq 0 ]; } || { [ "$expect" = refused ] && [ "$code" -ne 0 ]; }; then
        echo "  PASS  $what"
        pass=$((pass + 1))
    else
        echo "  FAIL  $what (expected $expect, exit code $code)"
        fail=$((fail + 1))
    fi
}

score_log() {
    local image="$1" log="$2"
    shift 2
    local entries=("$@")
    local name code index check_name expect description matched
    local seen=()
    for index in "${!entries[@]}"; do
        seen[index]=0
    done
    while read -r _ name code; do
        matched=0
        for index in "${!entries[@]}"; do
            IFS='|' read -r check_name expect description <<< "${entries[$index]}"
            if [ "$check_name" = "$name" ]; then
                check "$image: $description" "$expect" "$code"
                seen[index]=$(( seen[index] + 1 ))
                matched=1
                break
            fi
        done
        if [ "$matched" -eq 0 ]; then
            echo "  FAIL  $image reported an unknown check name: $name"
            fail=$((fail + 1))
        fi
    done < <(grep "^RESULT" "$log")
    for index in "${!entries[@]}"; do
        if [ "${seen[$index]}" -ne 1 ]; then
            IFS='|' read -r check_name expect description <<< "${entries[$index]}"
            echo "  FAIL  $image reported $check_name ${seen[$index]} times, the check table lists it once"
            fail=$((fail + 1))
        fi
    done
}

for image in "${DEB_IMAGES[@]}"; do
    work="$WORK/${image//[:\/]/-}"
    mkdir -p "$work"

    echo "=== DEB on $image: sign, verify, and refuse tampering (${ARCH}) ==="
    docker run --rm --platform "$PLATFORM" \
        -v "$REPO_ROOT:/src" -v "$work:/work" \
        -e "ARCH=$ARCH" "$image" bash -euo pipefail -c '
        work_uid=$(stat -c %u /work)
        work_gid=$(stat -c %g /work)
        trap "chown -R $work_uid:$work_gid /work" EXIT
        export DEBIAN_FRONTEND=noninteractive
        apt-get update -qq && apt-get install -y -qq gnupg dpkg-dev gzip >/dev/null

        export GNUPGHOME=/work/gnupg
        mkdir -p "$GNUPGHOME" && chmod 700 "$GNUPGHOME"
        gpg --batch --quiet --passphrase "" --quick-generate-key "Dash0 Test Signing <test@invalid>" rsa4096 cert never
        CERT=$(gpg --list-secret-keys --with-colons | awk -F: "/^fpr:/ {print \$10; exit}")
        gpg --batch --quiet --passphrase "" --quick-add-key "$CERT" rsa4096 sign never
        SUB=$(gpg --list-keys --with-colons "$CERT" | awk -F: "/^sub:/ {s=1; next} /^fpr:/ {if (s) {print \$10; exit}}")
        KEY="${SUB}!"

        mkdir -p /work/apt/pool
        cp /src/build/packages/*_"$ARCH".deb /src/build/packages/*_all.deb /work/apt/pool/ 2>/dev/null || true
        GPG_KEY_ID="$KEY" /src/repo/generate-apt-repo.sh /work/apt >/dev/null
        gpg --export "$CERT" > /work/apt/dash0.gpg

        echo "deb [arch=$ARCH signed-by=/work/apt/dash0.gpg] file:///work/apt stable main" > /etc/apt/sources.list.d/dash0.list
        rm -f /etc/apt/sources.list /etc/apt/sources.list.d/*.sources

        # A signed repository with the key pinned must update and install cleanly.
        apt-get update -qq >/dev/null 2>&1 && echo "RESULT update-signed 0" || echo "RESULT update-signed 1"
        apt-get install -y -qq dash0-injector >/dev/null 2>&1 && echo "RESULT install-signed 0" || echo "RESULT install-signed 1"
        apt-get remove -y -qq dash0-injector >/dev/null 2>&1 || true
        rm -f /etc/apt/sources.list.d/*.sources

        # Tamper the index. The Release signature still verifies, but Release
        # records the checksum of Packages, so the chain breaks one link down.
        #
        # Every copy has to be tampered, including the by-hash one. With
        # Acquire-By-Hash the client fetches the content-addressed path, so
        # corrupting only the path-addressed file proves nothing: apt reads the
        # intact by-hash copy and succeeds, which looks like a verification failure
        # to catch and is actually by-hash working as intended.
        d=/work/apt/dists/stable/main/binary-$ARCH
        printf "\n" >> "$d/Packages"
        gzip -kf "$d/Packages"
        for h in "$d"/by-hash/SHA256/*; do printf "\n" >> "$h"; done
        # The cached lists have to go, or apt sees an unchanged Release, concludes
        # nothing moved, and never refetches the index it already trusts -- so the
        # update succeeds without ever reading the tampered file.
        rm -rf /var/lib/apt/lists/*
        apt-get update -qq >/dev/null 2>&1 && echo "RESULT tampered-index 0" || echo "RESULT tampered-index 1"

        # Restore, then tamper a package. Release and Packages both verify; the
        # per-package checksum in Packages is the link that must catch this.
        GPG_KEY_ID="$KEY" /src/repo/generate-apt-repo.sh /work/apt >/dev/null
        rm -rf /var/lib/apt/lists/*
        apt-get update -qq >/dev/null 2>&1
        deb=$(ls /work/apt/pool/dash0-injector_*.deb | head -1)
        printf "corrupted" >> "$deb"
        apt-get install -y -qq --reinstall dash0-injector >/dev/null 2>&1 && echo "RESULT tampered-package 0" || echo "RESULT tampered-package 1"

        # Restore the package, then drop the signature entirely. With signed-by
        # pinned, an unsigned repository must be refused rather than warned about.
        GPG_KEY_ID="$KEY" /src/repo/generate-apt-repo.sh /work/apt >/dev/null
        rm -f /work/apt/dists/stable/InRelease /work/apt/dists/stable/Release.gpg
        rm -rf /var/lib/apt/lists/*
        apt-get update -qq >/dev/null 2>&1 && echo "RESULT unsigned-refused 0" || echo "RESULT unsigned-refused 1"
    ' 2>&1 | tee "$work/deb.log" | grep -v "^RESULT" || true

    score_log "$image" "$work/deb.log" "${DEB_CHECKS[@]}"
    echo
done

for image in "${RPM_IMAGES[@]}"; do
    work="$WORK/${image//[:\/]/-}"
    mkdir -p "$work"

    echo "=== RPM on $image: sign, verify, and refuse tampering (${ARCH}) ==="
    docker run --rm --platform "$PLATFORM" \
        -v "$REPO_ROOT:/src" -v "$work:/work" \
        -e "ARCH=$ARCH" "$image" bash -euo pipefail -c '
        work_uid=$(stat -c %u /work)
        work_gid=$(stat -c %g /work)
        trap "chown -R $work_uid:$work_gid /work" EXIT
        stock_gnupg=
        if rpm -q gnupg2-minimal >/dev/null 2>&1; then stock_gnupg=gnupg2-minimal; fi
        dnf install -y -q --allowerasing createrepo_c rpm-sign gnupg2 >/dev/null 2>&1
        case "$ARCH" in amd64) RPMARCH=x86_64 ;; arm64) RPMARCH=aarch64 ;; esac

        export GNUPGHOME=/work/gnupg-rpm
        mkdir -p "$GNUPGHOME" && chmod 700 "$GNUPGHOME"
        gpg --batch --quiet --passphrase "" --quick-generate-key "Dash0 Test Signing <test@invalid>" rsa4096 cert never
        CERT=$(gpg --list-secret-keys --with-colons | awk -F: "/^fpr:/ {print \$10; exit}")
        gpg --batch --quiet --passphrase "" --quick-add-key "$CERT" rsa4096 sign never
        SUB=$(gpg --list-keys --with-colons "$CERT" | awk -F: "/^sub:/ {s=1; next} /^fpr:/ {if (s) {print \$10; exit}}")
        KEY="${SUB}!"

        mkdir -p /work/rpm/packages
        cp /src/build/packages/*."$RPMARCH".rpm /src/build/packages/*.noarch.rpm /work/rpm/packages/ 2>/dev/null || true
        GPG_KEY_ID="$KEY" /src/repo/generate-rpm-repo.sh /work/rpm >/dev/null
        gpg --export --armor "$CERT" > /work/rpm/dash0.asc
        rpm --import /work/rpm/dash0.asc
        if [ -n "$stock_gnupg" ]; then
            dnf install -y -q --allowerasing "$stock_gnupg" >/dev/null 2>&1
        fi

        # Every package must carry a good signature, checked directly rather than
        # inferred from a successful install.
        rpm -K /work/rpm/packages/*.rpm > /tmp/rpm-K.log 2>&1 || true
        if [ -s /tmp/rpm-K.log ] && ! grep -qv "digests signatures OK" /tmp/rpm-K.log; then
            echo "RESULT rpm-K 0"
        else
            echo "RESULT rpm-K 1"
        fi

        cat > /etc/yum.repos.d/dash0-local.repo <<EOF
[dash0-local]
name=Dash0 local
baseurl=file:///work/rpm/packages
enabled=1
gpgcheck=1
repo_gpgcheck=1
gpgkey=file:///work/rpm/dash0.asc
EOF

        dnf -y makecache --refresh --disablerepo="*" --enablerepo=dash0-local >/dev/null 2>&1 || true
        dnf clean all -q >/dev/null 2>&1 || true
        makecache_status=0
        dnf -y makecache --refresh --disablerepo="*" --enablerepo=dash0-local > /tmp/makecache.log 2>&1 || makecache_status=$?
        if [ "$makecache_status" -eq 0 ] \
            && ! grep -qiE "signature verification error" /tmp/makecache.log \
            && ! grep -qiE "GPG signature is not available" /tmp/makecache.log; then
            echo "RESULT repo-gpgcheck 0"
        else
            echo "RESULT repo-gpgcheck 1"
        fi
        dnf install -y -q --disablerepo="*" --enablerepo=dash0-local dash0-injector >/dev/null 2>&1 && echo "RESULT install-signed 0" || echo "RESULT install-signed 1"
        dnf remove -y -q dash0-injector >/dev/null 2>&1 || true

        # Tamper repomd.xml. Its detached signature is what repo_gpgcheck verifies,
        # so this must fail before any package is considered.
        cp /work/rpm/packages/repodata/repomd.xml /tmp/repomd.good
        printf "<!-- tampered -->" >> /work/rpm/packages/repodata/repomd.xml
        dnf clean all -q >/dev/null 2>&1 || true
        dnf -y makecache --refresh --disablerepo="*" --enablerepo=dash0-local > /tmp/tampered-repomd.log 2>&1 || true
        if dnf install -y -q --disablerepo="*" --enablerepo=dash0-local dash0-injector >/dev/null 2>&1; then
            echo "RESULT tampered-repomd 0"
        elif grep -qiE "signature verification error" /tmp/tampered-repomd.log; then
            echo "RESULT tampered-repomd 1"
        else
            echo "RESULT tampered-repomd 0"
        fi

        # Restore, then tamper a package. gpgcheck verifies the signature inside the
        # package itself, which is the check repo_gpgcheck cannot make.
        cp /tmp/repomd.good /work/rpm/packages/repodata/repomd.xml
        dnf clean all -q >/dev/null 2>&1 || true
        target=$(ls /work/rpm/packages/dash0-injector-*.rpm | head -1)
        printf "corrupted" >> "$target"
        rpm -K "$target" >/dev/null 2>&1 && echo "RESULT tampered-package 0" || echo "RESULT tampered-package 1"

        mkdir -p /work/rpm/unsigned
        cp /src/build/packages/*."$RPMARCH".rpm /src/build/packages/*.noarch.rpm /work/rpm/unsigned/ 2>/dev/null || true
        createrepo_c /work/rpm/unsigned >/dev/null 2>&1
        cat > /etc/yum.repos.d/dash0-unsigned.repo <<EOF
[dash0-unsigned]
name=Dash0 unsigned packages
baseurl=file:///work/rpm/unsigned
enabled=1
gpgcheck=1
repo_gpgcheck=0
gpgkey=file:///work/rpm/dash0.asc
EOF
        dnf clean all -q >/dev/null 2>&1 || true
        if dnf install -y -q --disablerepo="*" --enablerepo=dash0-unsigned dash0-injector > /tmp/unsigned-package.log 2>&1; then
            echo "RESULT unsigned-package 0"
        elif grep -qi "not signed" /tmp/unsigned-package.log; then
            echo "RESULT unsigned-package 1"
        else
            echo "RESULT unsigned-package 0"
        fi
    ' 2>&1 | tee "$work/rpm.log" | grep -v "^RESULT" || true

    score_log "$image" "$work/rpm.log" "${RPM_CHECKS[@]}"
    echo
done

echo "=== $pass passed, $fail failed, $EXPECTED expected ==="
[ "$fail" -eq 0 ]
