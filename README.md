# rdatabase

Сервис аналитических событий на Go: **пишет в Redis, периодически сбрасывает данные в ClickHouse**, отдаёт HTTP API для CRUD и аналитики и комплект SDK для популярных платформ.

```
SDK / curl ──► HTTP API ──► Redis (hash + sorted sets)
                              │  dirty queue
                              ▼
                       flusher (интервал)
                              │  JSONEachRow
                              ▼
                         ClickHouse
                              ▲
              чтение / аналитика (merge)
```

Главная идея: запись всегда быстрая и доступна (Redis), а тяжёлая аналитика хранится в ClickHouse. API читает обе стороны и отдаёт консистентную картину, включая только что созданные, изменённые и удалённые события.

## Возможности

- **Запись в Redis** без ожидания ClickHouse: событие сразу доступно по API.
- **Настраиваемый флаш** (`FLUSH_INTERVAL`, размер батча, число батчей, backoff, блокировка между инстансами).
- **ClickHouse через HTTP** без тяжёлых драйверов: `ReplacingMergeTree(version)`, дедупликация, `TTL`, `FINAL`.
- **CRUD API**: создание (одиночное и атомарный батч), чтение, частичное обновление, soft-delete.
- **Оптимистическая блокировка** через `ETag` / `If-Match` и монотонную `version`.
- **Аналитика**: группировка `type` / `namespace` / `user_id` с корректным наложением ещё не сброшенного буфера.
- **Согласованные чтения**: грязные записи перекрывают старые версии в ClickHouse, включая смену `type`/`namespace`/`timestamp`.
- **Отказоустойчивость**: если ClickHouse недоступен, события копятся в Redis; грязные записи никогда не вытесняются.
- **Ops**: `/healthz`, `/readyz`, `/v1/stats`, `/metrics` (Prometheus), ручной `POST /v1/admin/flush`.
- **Auth**: `X-API-Key` или `Authorization: Bearer`.
- **SDK**: Go, Node.js/TypeScript, Python, PHP, Ruby, Kotlin/Android, Swift/iOS.
- **OpenAPI 3.0**: [`openapi.yaml`](openapi.yaml) — можно сгенерировать клиент ещё под .NET, Dart/Flutter, Java и т.д.
- **Docker Compose** и multi-stage Dockerfile.

## Быстрый старт

### 1. Docker Compose (Redis + ClickHouse + сервис)

```bash
cp .env.example .env
# обязательно поменяйте RDB_API_KEYS
docker compose up -d --build
curl http://localhost:8080/healthz
```

Схема ClickHouse создаётся автоматически (`clickhouse.auto_create: true`).

### 2. Локально

Нужны Redis 7+ и ClickHouse 23.2+ (подойдёт 24/25).

```bash
cp config.example.yaml config.yaml
# отредактируйте api_keys и адреса
go run ./cmd/rdatabase -config config.yaml
```

Или только на переменных окружения:

```bash
export RDB_REDIS_ADDR=127.0.0.1:6379
export RDB_CLICKHOUSE_URL=http://127.0.0.1:8123
export RDB_API_KEYS=dev-key
go run ./cmd/rdatabase
```

Локальная демонстрация без ClickHouse (данные не переживут рестарт):

```bash
RDB_WAREHOUSE_TYPE=memory RDB_API_KEYS=dev-key go run ./cmd/rdatabase
```

### 3. Первый запрос

```bash
curl -sS -X POST http://localhost:8080/v1/events \
  -H 'X-API-Key: dev-key' \
  -H 'Content-Type: application/json' \
  -d '{
    "type": "signup",
    "user_id": "u-42",
    "properties": {"plan": "pro", "source": "landing"}
  }'
```

Ответ:

```json
{
  "id": "b1b7c4b2-6de9-4e05-9c61-4f4f7a8f0f11",
  "namespace": "default",
  "type": "signup",
  "user_id": "u-42",
  "timestamp": "2026-11-29T14:00:00.123Z",
  "properties": {"plan": "pro", "source": "landing"},
  "version": 1,
  "received_at": "2026-11-29T14:00:00.123Z",
  "updated_at": "2026-11-29T14:00:00.123Z"
}
```

## API за 60 секунд

Базовый URL: `http://localhost:8080`, авторизация: `X-API-Key: dev-key`.

```bash
BASE=http://localhost:8080
AUTH='X-API-Key: dev-key'

# Создать батч (атомарно, до 500)
curl -sS -X POST $BASE/v1/events/batch -H "$AUTH" -H 'Content-Type: application/json' -d '{
  "events": [
    {"id":"evt-1","type":"signup","user_id":"u1","timestamp":"2026-11-29T12:00:00Z"},
    {"id":"evt-2","type":"purchase","user_id":"u1","properties":{"amount":19.9}}
  ]
}'

# Получить
curl -sS $BASE/v1/events/evt-1 -H "$AUTH"

# Изменить (If-Match = текущая version)
curl -sS -X PATCH $BASE/v1/events/evt-1 -H "$AUTH" -H 'Content-Type: application/json' \
  -H 'If-Match: "1"' -d '{"properties":{"plan":"enterprise"}}'

# Список (свежие + исторические, без дублей)
curl -sS "$BASE/v1/events?namespace=default&limit=20" -H "$AUTH"

# Удалить (soft-delete; идемпотентно)
curl -sS -X DELETE $BASE/v1/events/evt-1 -H "$AUTH" -H 'If-Match: "2"'

# Аналитика: количество по типам
curl -sS "$BASE/v1/analytics/count?group_by=type&from=2026-11-01T00:00:00Z" -H "$AUTH"

# Принудительный флаш
curl -sS -X POST $BASE/v1/admin/flush -H "$AUTH"

# Статистика буфера и флашера
curl -sS $BASE/v1/stats -H "$AUTH"
```

Полное описание: [`openapi.yaml`](openapi.yaml), [`docs/API.md`](docs/API.md).

### Коды ответов

| Код | Когда |
|---|---|
| `200` / `201` / `204` | Успех |
| `400 validation_error` | Невалидное поле, неизвестное JSON-поле, пустой patch |
| `401 unauthorized` | Нет/неверный API-ключ |
| `404 not_found` | Событие не найдено |
| `409 conflict` | `id` уже существует |
| `412 precondition_failed` | `If-Match` не совпал с текущей `version` |
| `503 unavailable` | Redis/ClickHouse временно недоступны |

Ошибки всегда в формате:

```json
{"error":{"code":"validation_error","message":"...","field":"type"},"request_id":"..."}
```

## Консистентность и гарантии

- **Read-your-writes**: запись сначала попадает в Redis, поэтому сразу видна в `GET`, `list`, `count`.
- **At-least-once флаш**: флашер пишет в ClickHouse, затем снимает dirty-маркер. Падение между этими шагами приводит к повторной записи, которая безопасна: `ReplacingMergeTree` хранит строку с максимальной `version`.
- **Update/delete**: версия увеличивается через CAS в Redis; удаление — это tombstone (`is_deleted=1`). До флаша tombstone живёт в Redis, после — в ClickHouse. `GET` после удаления возвращает `404` в обоих случаях.
- **Чтение списка** исключает из ClickHouse все dirty-id и накладывает актуальные буферные версии. Поэтому смена `type`, `namespace`, `user_id` или `timestamp` не «протекает» старой строкой.
- **Аналитика** считает так же: из ClickHouse исключаются dirty-id, затем добавляются актуальные буферные записи. `total` — сумма всех групп, даже если `limit` обрезал `rows`.
- **ClickHouse недоступен**: запись продолжает работать, `GET` по id отдаётся из Redis; `list`/`count` возвращают `503`, потому что полная история недоступна. `warehouse_ok=false`, грязные события ждут восстановления.
- **Redis недоступен**: запись и обновление невозможны (`503`); `GET` по id может деградировать до ClickHouse; `count` вернёт `503`, `list` может отдать только ClickHouse. `/readyz` вернёт `503`.
- **Redis Cluster не поддерживается**: используются multi-key Lua-скрипты и глобальные sorted sets. Нужен standalone Redis или Sentinel.
- **Гарантия IDs**: клиентский `id` уникален навсегда. Попытка создать его повторно после удаления вернёт `409`, в том числе после вытеснения tombstone из Redis.

## Конфигурация

Файл `config.yaml` (все поля опциональны, есть дефолты), переменные окружения `RDB_*` перекрывают файл. Полный пример: [`config.example.yaml`](config.example.yaml).

| Переменная | По умолчанию | Описание |
|---|---|---|
| `RDB_SERVER_ADDR` | `:8080` | HTTP-адрес |
| `RDB_API_KEYS` | — | Список ключей через запятую; пусто = без auth |
| `RDB_REDIS_ADDR` | `127.0.0.1:6379` | Redis |
| `RDB_REDIS_PASSWORD` | — | Пароль Redis |
| `RDB_REDIS_DB` | `0` | Номер БД |
| `RDB_REDIS_PREFIX` | `rdb` | Префикс ключей |
| `RDB_WAREHOUSE_TYPE` | `clickhouse` | `clickhouse` или `memory` |
| `RDB_CLICKHOUSE_URL` | `http://127.0.0.1:8123` | HTTP endpoint |
| `RDB_CLICKHOUSE_DATABASE` | `rdatabase` | База |
| `RDB_CLICKHOUSE_TABLE` | `events` | Таблица |
| `RDB_CLICKHOUSE_TTL_DAYS` | `90` | TTL строк, `0` = без TTL |
| `RDB_FLUSH_INTERVAL` | `30s` | Период флаша |
| `RDB_FLUSH_BATCH_SIZE` | `500` | Событий за insert |
| `RDB_FLUSH_MAX_BATCHES` | `20` | Батчей за проход |
| `RDB_BUFFER_HOT_RETENTION` | `24h` | Сколько держать чистые события в Redis |
| `RDB_ANALYTICS_MAX_LIMIT` | `1000` | Максимум строк в ответе |
| `RDB_LOG_LEVEL` | `info` | `debug/info/warn/error` |
| `RDB_LOG_FORMAT` | `text` | `text/json` |

Актуальный список: `internal/config/config.go`.

## SDK

| Платформа | Путь | Установка | Тесты |
|---|---|---|---|
| Go | [`sdk/go`](sdk/go) | `go get github.com/rdatabase/rdatabase/sdk/go` | `go test` |
| Node.js / TypeScript | [`sdk/node`](sdk/node) | `npm install @rdatabase/sdk` (или локально) | `node --test` |
| Python | [`sdk/python`](sdk/python) | `pip install -e sdk/python` | `unittest` |
| PHP | [`sdk/php`](sdk/php) | `composer require rdatabase/sdk` | `php -l` + smoke |
| Ruby | [`sdk/ruby`](sdk/ruby) | `gem build rdatabase.gemspec && gem install ...` | `minitest` |
| Kotlin / Android | [`sdk/kotlin`](sdk/kotlin) | Gradle-модуль / local include | `gradle test` |
| Swift / iOS | [`sdk/swift`](sdk/swift) | Swift Package Manager | `swift test` |

Нет SDK под ваш язык? В [`openapi.yaml`](openapi.yaml) есть всё для генерации через `openapi-generator` (C#/.NET, Dart/Flutter, Java, Rust и др.). Подробнее: [`docs/SDK.md`](docs/SDK.md).

Примеры:

```go
client, _ := rdatabase.New(rdatabase.Config{BaseURL: "http://localhost:8080", APIKey: "dev-key"})
event, err := client.Capture(ctx, rdatabase.EventInput{
    Type: "signup", UserID: "u1", Properties: map[string]any{"plan": "pro"},
})
```

```python
from rdatabase import Client
client = Client("http://localhost:8080", api_key="dev-key")
event = client.capture("signup", user_id="u1", properties={"plan": "pro"})
```

```js
import { RDatabaseClient } from "@rdatabase/sdk";
const client = new RDatabaseClient({ baseUrl: "http://localhost:8080", apiKey: "dev-key" });
const event = await client.capture({ type: "signup", userId: "u1", properties: { plan: "pro" } });
```

```swift
let client = RDatabaseClient(config: .init(
    baseURL: URL(string: "http://localhost:8080")!,
    apiKey: "dev-key"
))
let event = try await client.capture(EventInput(type: "signup", userID: "u1"))
```

## Эксплуатация

- **Метрики**: `GET /metrics` (Prometheus). Ключевые: `rdatabase_buffer_pending`, `rdatabase_buffer_hot`, `rdatabase_flushed_events_total`, `rdatabase_flush_errors_total`, `rdatabase_http_requests_total`.
- **Health**: `/healthz` — процесс жив; `/readyz` — Redis доступен (ClickHouse-деградация отражается как `degraded`, но не роняет readiness); `/v1/health` — подробно.
- **Ручной флаш**: `POST /v1/admin/flush`.
- **Масштабирование**: несколько инстансов сервиса безопасны — запись сериализуется CAS в Redis, флаш защищён distributed lock. Redis должен быть один primary.
- **Бэкапы**: Redis AOF (в compose включён), ClickHouse — штатные бэкапы. Потеря Redis означает потерю только ещё не сброшенных событий.
- **Безопасность**: терминируйте TLS на reverse proxy, используйте длинные API-ключи, не выставляйте `/metrics` и `/v1/stats` наружу. Встроенного rate limiting нет — добавьте на прокси.

Подробнее: [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md), [`docs/OPERATIONS.md`](docs/OPERATIONS.md).

## Тесты

```bash
# Go
go test ./...

# SDK
make test-go-sdk
make test-node
make test-python
make test-ruby
make test-php
make test-swift
make test-kotlin
```

E2E против реальных Redis + ClickHouse:

```bash
make build
REDIS_ADDR=127.0.0.1:6379 CLICKHOUSE_URL=http://127.0.0.1:8123 ./scripts/e2e.sh
```

## Структура

```
cmd/rdatabase/            entrypoint
internal/api/             HTTP, auth, CORS, metrics, errors
internal/service/         CRUD, merged reads, analytics
internal/buffer/          Redis buffer + Lua CAS
internal/flusher/         periodic drain, lock, backoff
internal/warehouse/       interface, ClickHouse HTTP, memory
internal/config/          YAML + env
internal/app/             wiring, cleanup, shutdown
sdk/                      клиенты 7 платформ
openapi.yaml              контракт API
migrations/clickhouse.sql схема вручную
```

## Ограничения

- Redis Cluster не поддержан (см. выше).
- Нет встроенного TLS, rate limiting и RBAC; один уровень API-ключей.
- `analytics/count` работает в разрезе одного `namespace` (по умолчанию `default`).
- Клиентский `id` проверяется на уникальность в ClickHouse; при недоступном ClickHouse создание с явным `id` вернёт `503`.
- `memory` warehouse предназначен только для демо/тестов.

## Лицензия

MIT.
