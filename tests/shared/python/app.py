# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Minimal HTTP server for end-to-end testing. Nothing here knows about
# OpenTelemetry: the instrumentation arrives entirely through the injector and
# the Dash0 Python package, which is the property under test.
#
# Flask is installed from the base image's own packages, so the application
# environment carries no OpenTelemetry packages of its own and the
# distribution's double-instrumentation guard does not stand it down. Its
# instrumentation produces a SERVER span that continues the inbound trace
# context.
#
# The handler also touches sqlite3 and emits a log record.

import logging
import sqlite3

from flask import Flask

# The distribution attaches an OTLP handler to the root logger, so these records
# are exported without the application importing anything OpenTelemetry. Logged
# at error level so no severity threshold anywhere can drop them.
logger = logging.getLogger("python-testapp")

app = Flask(__name__)


@app.route("/")
def index():
    # Through a cursor: the instrumentation traces cursor execution, not the
    # Connection.execute shortcut.
    connection = sqlite3.connect(":memory:")
    cursor = connection.cursor()
    cursor.execute("create table t (x int)")
    cursor.execute("insert into t values (1)")
    cursor.execute("select * from t")
    cursor.fetchall()
    connection.close()

    logger.error("handled request to /")
    return "OK\n", 200, {"Content-Type": "text/plain"}


if __name__ == "__main__":
    logging.getLogger("werkzeug").setLevel(logging.WARNING)
    print("Test server listening on port 3000", flush=True)
    app.run(host="0.0.0.0", port=3000)
