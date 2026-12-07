#!/bin/sh
# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Appends E2E_INJECTOR_ENV to the injector's default_env.conf before starting
# the application, so that a test can configure the agent through that file
# rather than through the container environment.

set -eu

if [ -n "${E2E_INJECTOR_ENV:-}" ]; then
  printf '%s\n' "$E2E_INJECTOR_ENV" >> /etc/opentelemetry/injector/default_env.conf
fi

exec java -cp /app/classes App
