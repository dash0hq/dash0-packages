// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Entry point loaded via `node --require`, by the OpenTelemetry injector or
// manually.
//
// The Dash0 distribution boots itself as a side effect of being required, and
// already handles what a loader would otherwise have to: it dispatches on
// process.version between its bundled dependency trees, refuses unsupported
// Node.js versions, and guards against being instrumented twice. So this
// wrapper only has to require it from the bundled node_modules.
//
// @PACKAGE_NAME@ and @PACKAGE_VERSION@ below are substituted at package build
// time; this file is a template, not something to run from the source tree.
'use strict';

const path = require('path');

// Report which OS package instrumented the process, so a telemetry consumer can
// tell a host installed from the Dash0 repository apart from one instrumented
// some other way, and can correlate a change in behaviour with a package
// upgrade.
//
// Ours go first: the environment detector, and attributes_list in a
// configuration file, keep the last value for a repeated key, so anything the
// operator sets in default_env.conf still wins.
process.env.OTEL_RESOURCE_ATTRIBUTES = [
  'dash0.package.name=@PACKAGE_NAME@',
  'dash0.package.version=@PACKAGE_VERSION@',
  process.env.OTEL_RESOURCE_ATTRIBUTES,
]
  .filter(Boolean)
  .join(',');

// Bridge the standard endpoint variable to the one the distribution reads.
//
// This is not a convenience. The injector applies /etc/opentelemetry/injector/
// default_env.conf to instrumented processes, but it only forwards variables
// whose names begin with OTEL_ — a DASH0_ variable set there never reaches the
// process. Without this bridge the distribution stands down for want of an
// endpoint, and the package cannot be configured through the injector at all.
//
// A DASH0_-prefixed value set some other way, such as a systemd unit, still
// wins, so this only fills a gap rather than overriding intent.
//
// This applies with a configuration file in effect too. The distribution then
// uses the base URL only as the default for OTEL_EXPORTER_OTLP_ENDPOINT, which
// is already set to the same value. On Node.js versions too old for
// configuration files, it ignores the shipped file and needs the base URL to
// start at all.
if (
  !process.env.DASH0_OTEL_COLLECTOR_BASE_URL &&
  process.env.OTEL_EXPORTER_OTLP_ENDPOINT
) {
  // The distribution appends /v1/traces and friends itself, so hand it a base
  // URL with no trailing slash.
  process.env.DASH0_OTEL_COLLECTOR_BASE_URL =
    process.env.OTEL_EXPORTER_OTLP_ENDPOINT.replace(/\/+$/, '');
}

try {
  require(path.join(__dirname, 'node_modules', '@dash0', 'opentelemetry'));
} catch (err) {
  // A throw here would abort the --require phase and kill the host process
  // before the application starts. Losing telemetry is recoverable; taking
  // down the workload to report it is not.
  process.stderr.write(
    '[dash0-nodejs-autoinstrumentation] WARN: cannot auto-instrument Node.js process: ' +
      (err && err.message ? err.message : String(err)) +
      '\n'
  );
}
