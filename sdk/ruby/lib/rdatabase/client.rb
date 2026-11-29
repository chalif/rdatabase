# frozen_string_literal: true

module RDatabase
  # Thread-safe, dependency-free client for one rdatabase deployment.
  #
  #   client = RDatabase::Client.new(base_url: "http://localhost:8080", api_key: "dev")
  #   event = client.capture("signup", user_id: "u1", properties: { plan: "pro" })
  class Client
    attr_reader :base_url, :namespace

    def initialize(base_url: "http://localhost:8080", api_key: nil, namespace: nil, timeout: 15)
      @base_url = base_url.to_s.sub(%r{/+\z}, "")
      unless @base_url.match?(%r{\Ahttps?://}i)
        raise ArgumentError, "invalid base_url: #{base_url.inspect}"
      end
      @api_key = api_key
      @namespace = namespace
      @timeout = timeout
    end

    # Create one event. Returns a Hash with string keys.
    def capture(type, user_id: nil, properties: {}, id: nil, timestamp: nil, namespace: nil)
      payload = { "type" => type, "properties" => properties || {} }
      payload["user_id"] = user_id if user_id && !user_id.to_s.empty?
      payload["id"] = id if id && !id.to_s.empty?
      payload["timestamp"] = format_time(timestamp) if timestamp
      ns = namespace || @namespace
      payload["namespace"] = ns if ns && !ns.to_s.empty?
      request("POST", "/v1/events", body: payload)
    end

    # Atomically create a batch. Accepts hashes with string or symbol keys.
    def capture_batch(events)
      payloads = events.map do |event|
        payload = stringify_keys(event)
        if payload["userId"] && !payload["user_id"]
          payload["user_id"] = payload.delete("userId")
        end
        payload["namespace"] ||= @namespace if @namespace && !@namespace.empty?
        payload
      end
      request("POST", "/v1/events/batch", body: { "events" => payloads })
    end

    def get(id)
      request("GET", "/v1/events/#{escape(id)}")
    end

    def update(id, patch, version: nil)
      body = stringify_keys(patch)
      if body["userId"] && !body["user_id"]
        body["user_id"] = body.delete("userId")
      end
      headers = {}
      headers["If-Match"] = %("#{version}") if version
      request("PATCH", "/v1/events/#{escape(id)}", body: body, headers: headers)
    end

    def delete(id, version: nil)
      headers = {}
      headers["If-Match"] = %("#{version}") if version
      request("DELETE", "/v1/events/#{escape(id)}", headers: headers)
      nil
    end

    def list_events(namespace: nil, type: nil, user_id: nil, from: nil, to: nil, limit: nil, offset: nil)
      params = query_params(
        namespace: namespace, type: type, user_id: user_id,
        from: from, to: to, limit: limit, offset: offset
      )
      request("GET", "/v1/events", query: params)
    end

    def count(namespace: nil, type: nil, user_id: nil, from: nil, to: nil, group_by: "type", limit: nil)
      params = query_params(
        namespace: namespace, type: type, user_id: user_id,
        from: from, to: to, group_by: group_by, limit: limit
      )
      request("GET", "/v1/analytics/count", query: params)
    end

    def flush
      request("POST", "/v1/admin/flush") || {}
    end

    private

    def query_params(namespace:, type:, user_id:, from:, to:, limit: nil, offset: nil, group_by: nil)
      params = {}
      ns = namespace || @namespace
      params["namespace"] = ns if ns && !ns.to_s.empty?
      params["type"] = type if type && !type.to_s.empty?
      params["user_id"] = user_id if user_id && !user_id.to_s.empty?
      params["from"] = format_time(from) if from
      params["to"] = format_time(to) if to
      params["limit"] = limit.to_i if limit
      params["offset"] = offset.to_i if offset
      params["group_by"] = group_by if group_by && !group_by.to_s.empty?
      params
    end

    def request(method, path, body: nil, query: nil, headers: {})
      uri = URI.parse(@base_url + path)
      uri.query = URI.encode_www_form(query) if query && !query.empty?

      klass = {
        "GET" => Net::HTTP::Get,
        "POST" => Net::HTTP::Post,
        "PATCH" => Net::HTTP::Patch,
        "DELETE" => Net::HTTP::Delete
      }.fetch(method)

      req = klass.new(uri)
      req["Accept"] = "application/json"
      req["User-Agent"] = "rdatabase-ruby-sdk/0.1.0"
      req["X-API-Key"] = @api_key if @api_key && !@api_key.empty?
      headers.each { |k, v| req[k] = v }
      if body
        req["Content-Type"] = "application/json"
        req.body = JSON.generate(body)
      end

      response = Net::HTTP.start(
        uri.host, uri.port,
        use_ssl: uri.scheme == "https",
        open_timeout: @timeout, read_timeout: @timeout, write_timeout: @timeout
      ) { |http| http.request(req) }

      status = response.code.to_i
      raw = response.body.to_s
      decoded = nil
      unless raw.empty?
        begin
          decoded = JSON.parse(raw)
        rescue JSON::ParserError
          decoded = nil
        end
      end

      if status < 200 || status >= 300
        error = decoded.is_a?(Hash) && decoded["error"].is_a?(Hash) ? decoded["error"] : {}
        message = error["message"] || (raw.empty? ? "HTTP #{status}" : raw.strip)
        raise Error.new(
          status,
          error["code"] || "http_error",
          message,
          field: error["field"],
          request_id: decoded.is_a?(Hash) ? decoded["request_id"] : nil
        )
      end
      return nil if status == 204 || raw.empty?
      return decoded if decoded.is_a?(Hash)

      raise Error.new(status, "decode_error", "Response is not a JSON object")
    rescue Errno::ECONNREFUSED, Errno::EHOSTUNREACH, SocketError, Net::OpenTimeout, Net::ReadTimeout, Timeout::Error => e
      raise Error.new(0, "network_error", "Network error: #{e.message}")
    end

    def format_time(value)
      return value if value.is_a?(String)

      value = value.to_time if !value.is_a?(Time) && value.respond_to?(:to_time)
      value.getutc.iso8601(6)
    end

    def escape(value)
      URI.encode_www_form_component(value.to_s)
    end

    def stringify_keys(hash)
      hash.each_with_object({}) { |(k, v), out| out[k.to_s] = v }
    end
  end
end
