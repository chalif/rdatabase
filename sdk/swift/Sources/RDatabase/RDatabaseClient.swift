import Foundation

#if canImport(FoundationNetworking)
import FoundationNetworking
#endif

public struct RDatabaseConfig {
    public var baseURL: URL
    public var apiKey: String?
    public var namespace: String?
    public var timeout: TimeInterval
    public var session: URLSession?

    public init(
        baseURL: URL = URL(string: "http://localhost:8080")!,
        apiKey: String? = nil,
        namespace: String? = nil,
        timeout: TimeInterval = 15,
        session: URLSession? = nil
    ) {
        self.baseURL = baseURL
        self.apiKey = apiKey
        self.namespace = namespace
        self.timeout = timeout
        self.session = session
    }
}

/// Official Swift/iOS client for rdatabase.
///
/// ```swift
/// let client = RDatabaseClient(config: .init(
///     baseURL: URL(string: "http://localhost:8080")!,
///     apiKey: "dev-key"
/// ))
/// let event = try await client.capture(EventInput(type: "signup", userID: "u1"))
/// ```
public final class RDatabaseClient: @unchecked Sendable {
    private let config: RDatabaseConfig
    private let session: URLSession
    private let encoder = JSONEncoder()
    private let decoder = JSONDecoder()

    public init(config: RDatabaseConfig = RDatabaseConfig()) {
        self.config = config
        if let session = config.session {
            self.session = session
        } else {
            let configuration = URLSessionConfiguration.ephemeral
            configuration.timeoutIntervalForRequest = config.timeout
            configuration.requestCachePolicy = .reloadIgnoringLocalCacheData
            self.session = URLSession(configuration: configuration)
        }
    }

    public func capture(_ input: EventInput) async throws -> Event {
        var payload = input
        if payload.namespace == nil { payload.namespace = config.namespace }
        let body = try encoder.encode(payload)
        return try await send("POST", "/v1/events", body: body)
    }

    public func captureBatch(_ events: [EventInput]) async throws -> [Event] {
        let normalized = events.map { event -> EventInput in
            var copy = event
            if copy.namespace == nil { copy.namespace = config.namespace }
            return copy
        }
        struct Request: Encodable { let events: [EventInput] }
        struct Response: Decodable { let events: [Event] }
        let body = try encoder.encode(Request(events: normalized))
        let response: Response = try await send("POST", "/v1/events/batch", body: body)
        return response.events
    }

    public func get(_ id: String) async throws -> Event {
        try await send("GET", "/v1/events/\(escaped(id))")
    }

    public func update(_ id: String, patch: Patch, version: UInt64? = nil) async throws -> Event {
        if patch.isEmpty {
            throw RDatabaseError(status: 0, code: "invalid_argument", message: "patch must contain at least one field")
        }
        var headers: [String: String] = [:]
        if let version { headers["If-Match"] = "\"\(version)\"" }
        let body = try encoder.encode(patch)
        return try await send("PATCH", "/v1/events/\(escaped(id))", body: body, headers: headers)
    }

    public func delete(_ id: String, version: UInt64? = nil) async throws {
        var headers: [String: String] = [:]
        if let version { headers["If-Match"] = "\"\(version)\"" }
        try await sendVoid("DELETE", "/v1/events/\(escaped(id))", headers: headers)
    }

    public func list(_ params: ListParams = ListParams()) async throws -> ListResult {
        var query: [URLQueryItem] = []
        if let namespace = params.namespace ?? config.namespace { query.append(.init(name: "namespace", value: namespace)) }
        if let type = params.type { query.append(.init(name: "type", value: type)) }
        if let userID = params.userID { query.append(.init(name: "user_id", value: userID)) }
        if let from = params.from { query.append(.init(name: "from", value: from)) }
        if let to = params.to { query.append(.init(name: "to", value: to)) }
        if let limit = params.limit { query.append(.init(name: "limit", value: String(limit))) }
        if let offset = params.offset { query.append(.init(name: "offset", value: String(offset))) }
        return try await send("GET", "/v1/events", query: query)
    }

    public func count(_ params: CountParams = CountParams()) async throws -> CountResult {
        var query: [URLQueryItem] = []
        if let namespace = params.namespace ?? config.namespace { query.append(.init(name: "namespace", value: namespace)) }
        if let type = params.type { query.append(.init(name: "type", value: type)) }
        if let userID = params.userID { query.append(.init(name: "user_id", value: userID)) }
        if let from = params.from { query.append(.init(name: "from", value: from)) }
        if let to = params.to { query.append(.init(name: "to", value: to)) }
        query.append(.init(name: "group_by", value: params.groupBy))
        if let limit = params.limit { query.append(.init(name: "limit", value: String(limit))) }
        return try await send("GET", "/v1/analytics/count", query: query)
    }

    /// Forces a flush of buffered events into the warehouse.
    public func flush() async throws {
        try await sendVoid("POST", "/v1/admin/flush", body: Data("{}".utf8))
    }

    // MARK: - Transport

    private func send<T: Decodable>(
        _ method: String,
        _ path: String,
        query: [URLQueryItem] = [],
        body: Data? = nil,
        headers: [String: String] = [:]
    ) async throws -> T {
        let (data, status) = try await perform(method, path, query: query, body: body, headers: headers)
        do {
            return try decoder.decode(T.self, from: data)
        } catch {
            throw RDatabaseError(
                status: status,
                code: "decode_error",
                message: "Cannot decode response: \(error)"
            )
        }
    }

    private func sendVoid(
        _ method: String,
        _ path: String,
        query: [URLQueryItem] = [],
        body: Data? = nil,
        headers: [String: String] = [:]
    ) async throws {
        _ = try await perform(method, path, query: query, body: body, headers: headers)
    }

    private func perform(
        _ method: String,
        _ path: String,
        query: [URLQueryItem],
        body: Data?,
        headers: [String: String]
    ) async throws -> (Data, Int) {
        guard var components = URLComponents(url: config.baseURL, resolvingAgainstBaseURL: false) else {
            throw RDatabaseError(status: 0, code: "invalid_argument", message: "Invalid base URL")
        }
        let basePath = components.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        let relative = path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        components.path = "/" + [basePath, relative].filter { !$0.isEmpty }.joined(separator: "/")
        if !query.isEmpty { components.queryItems = query }
        guard let url = components.url else {
            throw RDatabaseError(status: 0, code: "invalid_argument", message: "Invalid request URL")
        }

        var request = URLRequest(url: url)
        request.httpMethod = method
        request.timeoutInterval = config.timeout
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        request.setValue("rdatabase-swift-sdk/0.1.0", forHTTPHeaderField: "User-Agent")
        if let apiKey = config.apiKey, !apiKey.isEmpty {
            request.setValue(apiKey, forHTTPHeaderField: "X-API-Key")
        }
        for (key, value) in headers {
            request.setValue(value, forHTTPHeaderField: key)
        }
        if let body {
            request.httpBody = body
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        }

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch {
            throw RDatabaseError(status: 0, code: "network_error", message: error.localizedDescription)
        }
        guard let http = response as? HTTPURLResponse else {
            throw RDatabaseError(status: 0, code: "network_error", message: "Invalid HTTP response")
        }
        if !(200..<300).contains(http.statusCode) {
            throw apiError(data: data, status: http.statusCode)
        }
        return (data, http.statusCode)
    }

    private func apiError(data: Data, status: Int) -> RDatabaseError {
        struct Body: Decodable {
            let code: String?
            let message: String?
            let field: String?
        }
        struct Envelope: Decodable {
            let error: Body?
            let requestID: String?
            enum CodingKeys: String, CodingKey {
                case error
                case requestID = "request_id"
            }
        }
        let envelope = try? decoder.decode(Envelope.self, from: data)
        let fallback = String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines)
        let message = envelope?.error?.message ?? (fallback?.isEmpty == false ? fallback! : "HTTP \(status)")
        return RDatabaseError(
            status: status,
            code: envelope?.error?.code ?? "http_error",
            message: message,
            field: envelope?.error?.field,
            requestID: envelope?.requestID
        )
    }

    private func escaped(_ value: String) -> String {
        var allowed = CharacterSet.urlPathAllowed
        allowed.remove(charactersIn: "/")
        return value.addingPercentEncoding(withAllowedCharacters: allowed) ?? value
    }
}
