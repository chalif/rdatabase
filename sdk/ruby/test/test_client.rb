# frozen_string_literal: true

require "minitest/autorun"
require "webrick"
require_relative "../lib/rdatabase"

class FakeAPI < WEBrick::HTTPServlet::AbstractServlet
  EVENT = {
    "id" => "e1",
    "namespace" => "tenant",
    "type" => "signup",
    "timestamp" => "2026-11-29T12:00:00Z",
    "properties" => {},
    "version" => 1,
    "received_at" => "2026-11-29T12:00:00Z",
    "updated_at" => "2026-11-29T12:00:00Z"
  }.freeze

  def initialize(server, requests)
    super(server)
    @requests = requests
  end

  def service(req, res)
    @requests << {
      method: req.request_method,
      path: req.path,
      url: req.request_uri.to_s,
      headers: req.header.transform_values(&:first),
      body: req.body.to_s.empty? ? nil : JSON.parse(req.body)
    }
    res["Content-Type"] = "application/json"
    case [req.request_method, req.path]
    when ["POST", "/v1/events"]
      res.status = 201
      res.body = JSON.generate(EVENT)
    when ["POST", "/v1/events/batch"]
      res.status = 201
      res.body = JSON.generate({ "events" => [EVENT, EVENT.merge("id" => "e2")] })
    when ["GET", "/v1/events"]
      res.status = 200
      res.body = JSON.generate({ "events" => [EVENT], "limit" => 10, "offset" => 0 })
    when ["GET", "/v1/analytics/count"]
      res.status = 200
      res.body = JSON.generate({
        "group_by" => "type", "from" => "2026-11-01T00:00:00Z",
        "to" => "2026-11-30T00:00:00Z", "total" => 2,
        "rows" => [{ "key" => "signup", "count" => 2 }]
      })
    when ["GET", "/v1/events/missing"]
      res.status = 404
      res.body = JSON.generate({
        "error" => { "code" => "not_found", "message" => "event not found" },
        "request_id" => "r1"
      })
    when ["DELETE", "/v1/events/e1"]
      res.status = 204
      res.body = ""
    when ["POST", "/v1/admin/flush"]
      res.status = 200
      res.body = JSON.generate({ "status" => "ok" })
    else
      res.status = 200
      res.body = JSON.generate(EVENT.merge("version" => 4, "type" => "purchase"))
    end
  end
end

class TestClient < Minitest::Test
  def setup
    @requests = []
    @server = WEBrick::HTTPServer.new(
      Port: 0,
      BindAddress: "127.0.0.1",
      Logger: WEBrick::Log.new(File::NULL),
      AccessLog: []
    )
    @server.mount("/", FakeAPI, @requests)
    @thread = Thread.new { @server.start }
    sleep 0.05
    port = @server.listeners.first.addr[1]
    @client = RDatabase::Client.new(
      base_url: "http://127.0.0.1:#{port}", api_key: "secret", namespace: "tenant"
    )
  end

  def teardown
    @server.shutdown
    @thread.join(2)
  end

  def test_capture
    event = @client.capture("signup", user_id: "u1", properties: { plan: "pro" })
    assert_equal "e1", event["id"]
    request = @requests.first
    assert_equal "secret", request[:headers]["x-api-key"]
    assert_equal "tenant", request[:body]["namespace"]
    assert_equal "u1", request[:body]["user_id"]
  end

  def test_update_and_error
    event = @client.update("e1", { type: "purchase" }, version: 3)
    assert_equal 4, event["version"]
    assert_equal '"3"', @requests.first[:headers]["if-match"]

    error = assert_raises(RDatabase::Error) { @client.get("missing") }
    assert_equal 404, error.status
    assert_equal "not_found", error.code
    assert_equal "r1", error.request_id
  end

  def test_list_and_count
    list = @client.list_events(type: "signup", limit: 10)
    assert_equal 1, list["events"].length
    query = @requests.first[:url]
    assert_includes query, "namespace=tenant"
    assert_includes query, "type=signup"

    count = @client.count(group_by: "type")
    assert_equal 2, count["total"]
    assert_equal "signup", count["rows"].first["key"]
  end

  def test_batch_delete_flush
    batch = @client.capture_batch([{ type: "a" }, { type: "b", user_id: "u2" }])
    assert_equal 2, batch["events"].length
    @client.delete("e1", version: 1)
    @client.flush
    assert_equal %w[POST DELETE POST], @requests.map { |r| r[:method] }
  end
end
