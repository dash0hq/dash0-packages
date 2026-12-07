// Copyright Dash0 Inc.
// SPDX-License-Identifier: Apache-2.0

// Minimal ASP.NET server for end-to-end testing. Nothing here references
// OpenTelemetry: the instrumentation arrives entirely through the injector and
// the Dash0 .NET package, which is the property under test.
//
// Every request to / makes an outbound HttpClient call to /downstream on the
// same server, so one request produces a SERVER span and a CLIENT span from two
// different instrumentations.

var builder = WebApplication.CreateBuilder(args);
var app = builder.Build();
var client = new HttpClient();

app.MapGet("/", async () =>
{
    await client.GetStringAsync("http://127.0.0.1:3000/downstream");
    return "OK";
});
app.MapGet("/downstream", () => "OK");

app.Run("http://0.0.0.0:3000");
