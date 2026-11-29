import XCTest
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
@testable import RDatabase

final class MockURLProtocol: URLProtocol {
    static var handler: ((URLRequest) throws -> (HTTPURLResponse, Data))?

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        guard let handler = MockURLProtocol.handler else {
            client?.urlProtocol(self, didFailWithError: URLError(.badServerResponse))
            return
        }
        do {
            let (response, data) = try handler(request)
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}
}

final class ClientTests: XCTestCase {
    private func makeClient() -> RDatabaseClient {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [MockURLProtocol.self]
        let session = URLSession(configuration: configuration)
        return RDatabaseClient(config: RDatabaseConfig(
            baseURL: URL(string: "https://rdb.test")!,
            apiKey: "secret",
            namespace: "tenant",
            session: session
        ))
    }

    private func response(_ request: URLRequest, _ status: Int, _ json: String) -> (HTTPURLResponse, Data) {
        let response = HTTPURLResponse(
            url: request.url!,
            statusCode: status,
            httpVersion: "HTTP/1.1",
            headerFields: ["Content-Type": "application/json"]
        )!
        return (response, Data(json.utf8))
    }

    private func eventJSON(id: String = "e1", type: String = "signup", version: Int = 1) -> String {
        """
        {"id":"\(id)","namespace":"tenant","type":"\(type)","user_id":"u1",
         "timestamp":"2026-11-29T12:00:00Z","properties":{"plan":"pro"},
         "version":\(version),"received_at":"2026-11-29T12:00:00Z",
         "updated_at":"2026-11-29T12:00:00Z"}
        """
    }

    private static func bodyData(_ request: URLRequest) -> Data? {
        if let body = request.httpBody { return body }
        guard let stream = request.httpBodyStream else { return nil }
        stream.open()
        defer { stream.close() }
        var data = Data()
        let buffer = UnsafeMutablePointer<UInt8>.allocate(capacity: 4096)
        defer { buffer.deallocate() }
        while stream.hasBytesAvailable {
            let read = stream.read(buffer, maxLength: 4096)
            if read <= 0 { break }
            data.append(buffer, count: read)
        }
        return data
    }

    func testCaptureSendsAuthAndNamespace() async throws {
        var captured: URLRequest?
        MockURLProtocol.handler = { request in
            captured = request
            return self.response(request, 201, self.eventJSON())
        }
        defer { MockURLProtocol.handler = nil }

        let event = try await makeClient().capture(
            EventInput(type: "signup", userID: "u1", properties: ["plan": "pro"])
        )
        XCTAssertEqual(event.id, "e1")
        XCTAssertEqual(event.properties["plan"], .string("pro"))
        XCTAssertEqual(captured?.value(forHTTPHeaderField: "X-API-Key"), "secret")

        let body = try XCTUnwrap(captured.flatMap(Self.bodyData))
        let object = try XCTUnwrap(JSONSerialization.jsonObject(with: body) as? [String: Any])
        XCTAssertEqual(object["namespace"] as? String, "tenant")
        XCTAssertEqual(object["user_id"] as? String, "u1")
        XCTAssertEqual(object["type"] as? String, "signup")
    }

    func testUpdateAndAPIError() async throws {
        MockURLProtocol.handler = { request in
            if request.url?.path.contains("missing") == true {
                return self.response(request, 404, #"{"error":{"code":"not_found","message":"event not found"},"request_id":"r1"}"#)
            }
            XCTAssertEqual(request.value(forHTTPHeaderField: "If-Match"), "\"3\"")
            return self.response(request, 200, self.eventJSON(type: "purchase", version: 4))
        }
        defer { MockURLProtocol.handler = nil }

        let client = makeClient()
        let event = try await client.update("e1", patch: Patch(type: "purchase"), version: 3)
        XCTAssertEqual(event.version, 4)
        do {
            _ = try await client.get("missing")
            XCTFail("expected error")
        } catch let error as RDatabaseError {
            XCTAssertEqual(error.status, 404)
            XCTAssertEqual(error.code, "not_found")
            XCTAssertEqual(error.requestID, "r1")
        }
    }

    func testListCountAndDelete() async throws {
        MockURLProtocol.handler = { request in
            XCTAssertEqual(request.value(forHTTPHeaderField: "X-API-Key"), "secret")
            if request.url?.path == "/v1/analytics/count" {
                return self.response(request, 200, #"{"group_by":"type","from":"2026-11-01T00:00:00Z","to":"2026-11-30T00:00:00Z","total":2,"rows":[{"key":"signup","count":2}]}"#)
            }
            if request.httpMethod == "DELETE" {
                return self.response(request, 204, "")
            }
            if request.httpMethod == "POST" {
                return self.response(request, 200, #"{"status":"ok"}"#)
            }
            return self.response(request, 200, "{\"events\":[\(self.eventJSON())],\"limit\":10,\"offset\":0}")
        }
        defer { MockURLProtocol.handler = nil }

        let client = makeClient()
        let list = try await client.list(ListParams(type: "signup", limit: 10))
        XCTAssertEqual(list.events.count, 1)
        XCTAssertEqual(list.limit, 10)
        let count = try await client.count(CountParams(groupBy: "type"))
        XCTAssertEqual(count.total, 2)
        XCTAssertEqual(count.rows.first?.key, "signup")
        try await client.delete("e1", version: 1)
        try await client.flush()
    }
}
