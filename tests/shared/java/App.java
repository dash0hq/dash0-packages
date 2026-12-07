// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Minimal HTTP server for end-to-end testing. Nothing here knows about
// OpenTelemetry: the instrumentation arrives entirely through the injector and
// the Dash0 Java package, which is the property under test.
//
// Every request to / makes an outbound HttpURLConnection call to /downstream on
// the same server, so one request produces both a SERVER span from
// com.sun.net.httpserver and a CLIENT span from HttpURLConnection.

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.Executors;

public final class App {

  private static final int PORT = 3000;
  private static final byte[] BODY = "OK\n".getBytes(StandardCharsets.UTF_8);

  private App() {}

  public static void main(String[] args) throws IOException {
    HttpServer server = HttpServer.create(new InetSocketAddress("0.0.0.0", PORT), 0);

    server.createContext("/downstream", App::respond);
    server.createContext(
        "/",
        exchange -> {
          callDownstream();
          respond(exchange);
        });

    server.setExecutor(Executors.newFixedThreadPool(4));

    server.start();
    System.out.println("Test server listening on port " + PORT);
    System.out.flush();
  }

  private static void callDownstream() {
    try {
      HttpURLConnection connection =
          (HttpURLConnection)
              URI.create("http://127.0.0.1:" + PORT + "/downstream").toURL().openConnection();
      connection.setRequestMethod("GET");
      try (InputStream in = connection.getInputStream()) {
        in.transferTo(OutputStream.nullOutputStream());
      }
      connection.disconnect();
    } catch (IOException e) {
      System.err.println("downstream call failed: " + e);
    }
  }

  private static void respond(HttpExchange exchange) throws IOException {
    exchange.sendResponseHeaders(200, BODY.length);
    try (OutputStream out = exchange.getResponseBody()) {
      out.write(BODY);
    }
  }
}
