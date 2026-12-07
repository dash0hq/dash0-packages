# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Entry point for the Dash0 OpenTelemetry Ruby distribution installed as an OS
# package.
#
# The injector adds `-r <this file>` to RUBYOPT for every Ruby process it
# instruments, and points OTEL_RUBY_ADDITIONAL_GEM_PATH at this file's
# directory, where the distribution finds its bundled gems. The distribution
# boots itself as a side effect of being required, and already refuses
# unsupported Ruby versions and guards against double instrumentation, so this
# wrapper only sets the environment the distribution reads and requires it.
#
# @PACKAGE_NAME@, @PACKAGE_VERSION@ and @DISTRIBUTION@ are substituted at
# package build time; this file is a template, not something to run from the
# source tree.
#
# IMPORTANT: This file is required into every Ruby process on the host,
# including Rubies the distribution does not support, so it must parse on old
# Rubies and must never raise: an exception here aborts an application that has
# nothing to do with us.

begin
  dash0_attributes_var = 'OTEL_RESOURCE_ATTRIBUTES'
  dash0_inherited_attributes = ENV[dash0_attributes_var]

  # Report which OS package instrumented the process. Ours go first: the
  # attribute list is last-wins, so anything the operator sets in
  # default_env.conf still overrides them.
  ENV[dash0_attributes_var] = [
    'dash0.package.name=@PACKAGE_NAME@',
    'dash0.package.version=@PACKAGE_VERSION@',
    dash0_inherited_attributes
  ].compact.reject { |value| value.strip.empty? }.join(',')

  # Accept the standard endpoint variable as the collector base URL, as the
  # other Dash0 language packages do. A DASH0_ value set explicitly still wins,
  # and a configuration file defines its own endpoints. With OTEL_CONFIG_FILE
  # unset, the distribution reads the shipped file, so that counts as one too.
  dash0_unset = lambda { |name| ENV[name].nil? || ENV[name].strip.empty? }
  dash0_config_file = !dash0_unset.call('OTEL_CONFIG_FILE') || File.file?('/etc/opentelemetry/ruby/otel-config.yaml')
  if dash0_unset.call('DASH0_OTEL_COLLECTOR_BASE_URL') && !dash0_config_file &&
     !dash0_unset.call('OTEL_EXPORTER_OTLP_ENDPOINT')
    ENV['DASH0_OTEL_COLLECTOR_BASE_URL'] = ENV['OTEL_EXPORTER_OTLP_ENDPOINT'].strip.sub(%r{/+\z}, '')
  end

  require File.join(File.dirname(File.expand_path(__FILE__)), 'gems', '@DISTRIBUTION@', 'lib', 'dash0-opentelemetry')

  # When the distribution stood down, this package instrumented nothing, so the
  # attributes claiming otherwise come back out, including for child processes,
  # which inherit the environment.
  booted = defined?(Dash0::OpenTelemetry::Boot) && Dash0::OpenTelemetry::Boot.booted?
  ENV[dash0_attributes_var] = dash0_inherited_attributes unless booted
rescue StandardError, ScriptError => e
  warn "[@PACKAGE_NAME@] WARN: cannot auto-instrument Ruby process: #{e.class}: #{e.message}"
end
