#!/bin/bash

# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

cat > /etc/yum.repos.d/dash0.repo <<EOF
[dash0]
name=Dash0
baseurl=file:///local-repo/packages
enabled=1
gpgcheck=0
EOF

dnf makecache -y --refresh --disablerepo="*" --enablerepo=dash0
dnf install -y --disablerepo="*" --enablerepo=dash0 dash0-opentelemetry
