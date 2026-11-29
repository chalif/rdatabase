import Foundation

/// A non-2xx API response (`status > 0`) or a transport failure (`status == 0`).
public struct RDatabaseError: Error, LocalizedError, Sendable, Equatable {
    public let status: Int
    public let code: String
    public let message: String
    public let field: String?
    public let requestID: String?

    public init(
        status: Int,
        code: String,
        message: String,
        field: String? = nil,
        requestID: String? = nil
    ) {
        self.status = status
        self.code = code
        self.message = message
        self.field = field
        self.requestID = requestID
    }

    public var errorDescription: String? { message }
}
