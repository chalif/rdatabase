# rdatabase Swift SDK

iOS 15+, macOS 12+, Swift 5.9+.

## Подключение (SPM)

```swift
.package(path: "../sdk/swift")
```

или добавьте URL репозитория и продукт `RDatabase`.

## Использование

```swift
import RDatabase

let client = RDatabaseClient(config: .init(
    baseURL: URL(string: "http://localhost:8080")!,
    apiKey: "dev-key",
    namespace: "default"
))

let event = try await client.capture(EventInput(
    type: "signup",
    userID: "u1",
    properties: ["plan": "pro"]
))

let updated = try await client.update(
    event.id,
    patch: Patch(properties: ["plan": "enterprise"]),
    version: event.version
)

let page = try await client.list(ListParams(type: "signup", limit: 20))
let stats = try await client.count(CountParams(groupBy: "type"))
try await client.delete(event.id, version: updated.version)
try await client.flush()
```

- `Event.timestamp` — строка RFC3339; `RDatabaseTime.string(from:)`/`date(from:)` помогают.
- Произвольные `properties` — `[String: JSONValue]` (литералы поддерживаются).
- `RDatabaseError` содержит `status`, `code`, `message`, `field`, `requestID`.
- iOS: для HTTP в разработке добавьте ATS-исключение или используйте HTTPS.

Тесты:

```bash
cd sdk/swift && swift test --disable-sandbox
```
