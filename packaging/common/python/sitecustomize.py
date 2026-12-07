# -*- coding: utf-8 -*-
# Entry point for the Dash0 OpenTelemetry Python distribution installed as an OS package.
#
# The injector prepends this file's directory to the PYTHONPATH of every process it instruments, and Python's `site`
# machinery imports the first `sitecustomize` it finds there on interpreter startup.
#
# The distribution ships its own bootstrap inside the wheel, at dash0/opentelemetry/injector/sitecustomize.py, and
# documents that a consumer building an injectable tree copies it to <dir>/sitecustomize.py. This package does not copy
# it: it wraps it, so that the package can record which OS package instrumented the process before the SDK starts,
# without editing vendored code. The wrapper executes the bootstrap with __file__ set to this file's path, which is the
# only thing the bootstrap reads it for (it derives its own site directory from it), so the bootstrap behaves exactly
# as if it had been copied here.
#
# IMPORTANT: This file must be valid Python 2.7+, for the same reason the bootstrap must be. It lands on the PYTHONPATH
# of every Python process on the host, including interpreters this distribution does not support, so it must at least
# parse there and fail quietly rather than crash the process. The PEP-263 encoding declaration above must stay on the
# first or second line. Nothing here may raise: a traceback out of sitecustomize breaks an application that has nothing
# to do with us.

from __future__ import print_function
import os
import sys

_site = os.path.dirname(os.path.abspath(__file__))
_bootstrap = os.path.join(_site, "dash0", "opentelemetry", "injector", "sitecustomize.py")

_attributes_var = "OTEL_RESOURCE_ATTRIBUTES"


def _warn(message):
    print(
        '{"level": "warn", "message": "%s", "logger_name": "dash0", '
        '"dash0.monitoring.telemetry_collection_issue": true}' % message,
        file=sys.stderr)


def _read_bootstrap():
    try:
        handle = open(_bootstrap)
    except (IOError, OSError):
        return None
    try:
        return handle.read()
    finally:
        handle.close()


def _with_package_attributes(inherited):
    # Prepended, not appended: OTEL_RESOURCE_ATTRIBUTES is last-wins, so an operator or application setting either
    # attribute explicitly keeps overriding the build-time values.
    attributes = [
        "dash0.package.name=@PACKAGE_NAME@",
        "dash0.package.version=@PACKAGE_VERSION@",
    ]
    if inherited:
        attributes.append(inherited)
    return ",".join(attributes)


def _run():
    source = _read_bootstrap()
    if source is None:
        # Nothing to run, so nothing is instrumented and no attributes should be claimed.
        _warn("cannot auto-instrument Python process: the Dash0 distribution bootstrap is missing from this package")
        return

    # Whether the bootstrap stood down is read off sys.path, because that is what it actually does: every one of its
    # stand-down paths ends with this directory removed from sys.path, and it is left on sys.path when it activates.
    # The environment variable the bootstrap also clears is not usable as a signal -- the injector never exports it, it
    # only sets PYTHONPATH, so it is absent whether or not anything stood down.
    was_on_path = _site in sys.path
    inherited = os.environ.get(_attributes_var)

    # Set before executing the bootstrap: it initializes the SDK, which reads the resource attributes as it starts.
    os.environ[_attributes_var] = _with_package_attributes(inherited)

    scope = {"__file__": os.path.join(_site, "sitecustomize.py"), "__name__": "sitecustomize"}
    try:
        exec(compile(source, _bootstrap, "exec"), scope)
    except Exception as e:
        _warn("cannot auto-instrument Python process: error running the Dash0 distribution bootstrap: %s: %s"
              % (type(e).__name__, e))

    # When the bootstrap stood down, this process is not instrumented by this package, so the attributes claiming
    # otherwise have to come back out -- including for child processes, which inherit the environment.
    if was_on_path and _site not in sys.path:
        if inherited is None:
            os.environ.pop(_attributes_var, None)
        else:
            os.environ[_attributes_var] = inherited


_run()
