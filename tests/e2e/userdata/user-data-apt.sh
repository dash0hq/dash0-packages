#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

cat > /etc/apt/sources.list.d/dash0.sources <<EOF
Types: deb
URIs: file:///local-repo
Suites: stable
Components: main
Trusted: yes
EOF

apt-get update
apt-get install -y curl gnupg ca-certificates
apt-get install -y dash0-opentelemetry
