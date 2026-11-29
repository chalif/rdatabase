# SDK

## Общий контракт

Все SDK — тонкие обёртки над HTTP API. Они не дублируют бизнес-логику и не работают с Redis/ClickHouse напрямую.

| Операция | HTTP | Семантика |
|---|---|---|
| `capture` | `POST /v1/events` | создание; `201`, `ETag` |
| `captureBatch` | `POST /v1/events/batch` | атомарно, до 500 |
| `get` | `GET /v1/events/{id}` | `404` для удалённых |
| `update` | `PATCH /v1/events/{id}` | `If-Match` при передаче версии |
| `delete` | `DELETE /v1/events/{id}` | идемпотентно, `204` |
| `list` | `GET /v1/events` | merge hot + warehouse |
| `count` | `GET /v1/analytics/count` | группы по type/namespace/user_id |
| `flush` | `POST /v1/admin/flush` | принудительный drain |

Общие правила:

- `baseUrl` — без завершающего `/`; клиенты нормализуют.
- `apiKey` → `X-API-Key`.
- `namespace` по умолчанию подставляется в записи и запросы.
- Время — RFC3339; Python/Go принимают нативные типы, остальные — строки.
- `update`/`delete` с версией → `If-Match: "<version>"`; `412` при конфликте.
- Ошибка содержит `status` (0 для сети), `code`, `message`, `field?`, `requestId?`.
- HTTP 503 означает временную недоступность; клиенты не делают автоматических retry, чтобы не создавать дубликаты. Для `GET`/`list`/`count` retry безопасен; для записи используйте собственный idempotency key (клиентский `id`).

## Go

```bash
go get github.com/rdatabase/rdatabase/sdk/go
```

```go
client, _ := rdatabase.New(rdatabase.Config{BaseURL: "http://localhost:8080", APIKey: "dev-key"})
e, err := client.Capture(ctx, rdatabase.EventInput{Type: "signup", UserID: "u1"})
```

Особенности: контекст во всех методах, `*APIError`, хелперы `Version`, `Time`, `Properties`.

## Node.js / TypeScript

```bash
npm install @rdatabase/sdk
```

```js
const c = new RDatabaseClient({ baseUrl: "http://localhost:8080", apiKey: "dev-key" });
const e = await c.capture({ type: "signup", userId: "u1" });
```

Особенности: ESM, Node 18+, `userId`/`user_id` на входе, snake_case в ответах, типы в `index.d.ts`.

## Python

```bash
pip install -e sdk/python
```

```python
c = Client("http://localhost:8080", api_key="dev-key")
e = c.capture("signup", user_id="u1")
```

Особенности: dataclasses, `datetime`, sync, без зависимостей. `from`/`to` называются `start`/`end`.

## PHP

```bash
composer require rdatabase/sdk
```

```php
$c = new RDatabase\Client('http://localhost:8080', 'dev-key');
$e = $c->capture('signup', userId: 'u1');
```

Особенности: curl, массивы, `DateTimeInterface`, `RDatabaseException`.

## Ruby

```bash
gem build rdatabase.gemspec && gem install rdatabase-0.1.0.gem
```

```ruby
c = RDatabase::Client.new(base_url: "http://localhost:8080", api_key: "dev-key")
e = c.capture("signup", user_id: "u1")
```

Особенности: `net/http`, хэши, `RDatabase::Error`.

## Kotlin / Android

Gradle-модуль `sdk/kotlin` (есть wrapper, JDK 17+). Синхронные методы + OkHttp; вызывайте из `Dispatchers.IO`.

```kotlin
val c = RDatabaseClient(RDatabaseConfig(baseUrl = "http://10.0.2.2:8080", apiKey = "dev-key"))
val e = c.capture(EventInput(type = "signup", userId = "u1"))
```

## Swift / iOS

SPM-пакет `sdk/swift`, async/await, `URLSession`.

```swift
let c = RDatabaseClient(config: .init(baseURL: URL(string: "http://localhost:8080")!, apiKey: "dev-key"))
let e = try await c.capture(EventInput(type: "signup", userID: "u1"))
```

## Чего нет в SDK

- автоматического offline-буфера/ретраев (мобильные приложения обычно добавляют свою очередь);
- стриминга/websocket;
- батчинга по таймеру (батч отправляется явно);
- OAuth/RBAC (только API-ключ).

## Генерация под другие языки

```bash
openapi-generator-cli generate -i openapi.yaml -g csharp -o sdk/dotnet
openapi-generator-cli generate -i openapi.yaml -g dart -o sdk/dart
openapi-generator-cli generate -i openapi.yaml -g java -o sdk/java
```

Контракт специально не использует vendor-specific поля, поэтому генерация работает «из коробки». Для мобильных платформ проверьте настройки таймаутов и TLS.
