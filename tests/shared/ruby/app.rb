# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Minimal HTTP server for end-to-end testing. Nothing here knows about
# OpenTelemetry: the instrumentation arrives entirely through the injector and
# the Dash0 Ruby package, which is the property under test.
#
# Sinatra brings the Rack middleware that produces a SERVER span continuing the
# inbound trace context. Every request to / also makes an outbound Net::HTTP
# call to /downstream on the same server, so one request produces a client
# span too. net/http is required after the distribution has booted, which also
# exercises its handling of libraries loaded late.

require 'sinatra/base'

class TestApp < Sinatra::Base
  set :bind, '0.0.0.0'
  set :port, 3000
  set :server, 'webrick'
  set :logging, false

  get '/' do
    require 'net/http'
    Net::HTTP.get_response(URI('http://127.0.0.1:3000/downstream'))
    content_type 'text/plain'
    "OK\n"
  end

  get '/downstream' do
    content_type 'text/plain'
    "OK\n"
  end
end

$stdout.puts 'Test server listening on port 3000'
$stdout.flush
TestApp.run!
