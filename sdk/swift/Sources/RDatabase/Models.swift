import Foundation

/// A stored event. Timestamps are RFC3339 strings so the client does not impose
/// a particular date-decoding strategy.
public struct Event: Codable, Sendable, Identifiable {
    public let id: String
    public let namespace: String
    public let type: String
    public let userID: String?
    public let timestamp: String
    public let properties: [String: JSONValue]
    public let version: UInt64
    public let deleted: Bool?
    public let receivedAt: String?
    public let updatedAt: String?

    enum CodingKeys: String, CodingKey {
        case id, namespace, type, timestamp, properties, version, deleted
        case userID = "user_id"
        case receivedAt = "received_at"
        case updatedAt = "updated_at"
    }
}

/// Payload for creating an event.
public struct EventInput: Encodable, Sendable {
    public var type: String
    public var userID: String?
    public var properties: [String: JSONValue]?
    public var id: String?
    public var namespace: String?
    public var timestamp: String?

    public init(
        type: String,
        userID: String? = nil,
        properties: [String: JSONValue]? = nil,
        id: String? = nil,
        namespace: String? = nil,
        timestamp: String? = nil
    ) {
        self.type = type
        self.userID = userID
        self.properties = properties
        self.id = id
        self.namespace = namespace
        self.timestamp = timestamp
    }

    enum CodingKeys: String, CodingKey {
        case type, properties, id, namespace, timestamp
        case userID = "user_id"
    }
}

/// Partial update; nil fields are unchanged by the server.
public struct Patch: Encodable, Sendable {
    public var type: String?
    public var namespace: String?
    public var userID: String?
    public var timestamp: String?
    public var properties: [String: JSONValue]?

    public init(
        type: String? = nil,
        namespace: String? = nil,
        userID: String? = nil,
        timestamp: String? = nil,
        properties: [String: JSONValue]? = nil
    ) {
        self.type = type
        self.namespace = namespace
        self.userID = userID
        self.timestamp = timestamp
        self.properties = properties
    }

    public var isEmpty: Bool {
        type == nil && namespace == nil && userID == nil && timestamp == nil && properties == nil
    }

    enum CodingKeys: String, CodingKey {
        case type, namespace, timestamp, properties
        case userID = "user_id"
    }
}

public struct ListParams: Sendable {
    public var namespace: String?
    public var type: String?
    public var userID: String?
    public var from: String?
    public var to: String?
    public var limit: Int?
    public var offset: Int?

    public init(
        namespace: String? = nil,
        type: String? = nil,
        userID: String? = nil,
        from: String? = nil,
        to: String? = nil,
        limit: Int? = nil,
        offset: Int? = nil
    ) {
        self.namespace = namespace
        self.type = type
        self.userID = userID
        self.from = from
        self.to = to
        self.limit = limit
        self.offset = offset
    }
}

public struct ListResult: Decodable, Sendable {
    public let events: [Event]
    public let limit: Int
    public let offset: Int
}

public struct CountParams: Sendable {
    public var namespace: String?
    public var type: String?
    public var userID: String?
    public var from: String?
    public var to: String?
    public var groupBy: String
    public var limit: Int?

    public init(
        namespace: String? = nil,
        type: String? = nil,
        userID: String? = nil,
        from: String? = nil,
        to: String? = nil,
        groupBy: String = "type",
        limit: Int? = nil
    ) {
        self.namespace = namespace
        self.type = type
        self.userID = userID
        self.from = from
        self.to = to
        self.groupBy = groupBy
        self.limit = limit
    }
}

public struct GroupCount: Decodable, Sendable {
    public let key: String
    public let count: UInt64
}

public struct CountResult: Decodable, Sendable {
    public let groupBy: String
    public let from: String
    public let to: String
    public let total: UInt64
    public let rows: [GroupCount]
    public let pendingDirty: Int?

    enum CodingKeys: String, CodingKey {
        case from, to, total, rows
        case groupBy = "group_by"
        case pendingDirty = "pending_dirty"
    }
}

/// RFC3339 helper for the timestamp fields, which are strings on the wire.
public enum RDatabaseTime {
    public static func string(from date: Date) -> String {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        formatter.timeZone = TimeZone(secondsFromGMT: 0)
        return formatter.string(from: date)
    }

    public static func date(from string: String) -> Date? {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        if let date = formatter.date(from: string) {
            return date
        }
        formatter.formatOptions = [.withInternetDateTime]
        return formatter.date(from: string)
    }
}
