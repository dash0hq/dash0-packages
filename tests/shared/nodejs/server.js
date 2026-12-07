// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Minimal HTTP server for end-to-end testing. Nothing here knows about
// OpenTelemetry: the instrumentation arrives entirely through the injector and
// the Dash0 Node.js package, which is the property under test.

const http = require("http");

const server = http.createServer((req, res) => {
  res.writeHead(200, { "Content-Type": "text/plain" });
  res.end("OK\n");
});

server.listen(3000, () => {
  console.log("Test server listening on port 3000");
});
