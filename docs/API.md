# HTTP API

Контракт: [`openapi.yaml`](../openapi.yaml). Все ответы — JSON, кроме `/metrics` и `204`.

## Аутентификация

Если в конфиге задан хотя бы один ключ, каждый запрос (кроме `/`, `/healthz`, `/readyz`, `/v1/health`) требует:

```
X-API-Key: <key>
```

или

```
Authorization: Bearer <key>
```

Сравнение ключей — constant-time. Пустой список ключей отключает auth; сервис пишет предупреждение в лог.

## Формат ошибок

```json
{
  "error": {
    "code": "validation_error",
    "message": "type: must match ...",
    "field": "type"
  },
  "request_id": "f1e2..."
}
```

`X-Request-ID` возвращается всегда; можно передать свой (безопасные символы) для корреляции.

## События

### POST /v1/events

Создать одно событие.

```json
{
  "id": "optional-client-id",
  "namespace": "default",
  "type": "signup",
  "user_id": "u1",
  "timestamp": "2026-11-29T12:00:00Z",
  "properties": {"plan": "pro"}
}
```

- `type` обязателен, `[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}`.
- `namespace` по умолчанию `default`.
- `timestamp` по умолчанию — время сервера; события из будущего > `buffer.max_clock_skew` отклоняются.
- `properties` — произвольный JSON-объект, лимит 64 KiB (настраивается).
- `id` — опционально; после удаления повторное использование запрещено (`409`).
- Ответ `201`, заголовки `ETag: "1"`, `Location`.

### POST /v1/events/batch

```json
{"events": [{"type": "a"}, {"type": "b"}]}
```

До 500 событий. Атомарно: при конфликте любого id не создаётся ни одно. Дубликаты id внутри батча — `400`. Ответ `201`:

```json
{"events": [{...}, {...}]}
```

### GET /v1/events/{id}

`200` + `ETag: "<version>"`. При `If-None-Match` с текущим ETag — `304`. Удалённое событие — `404`.

### PATCH /v1/events/{id}

Любое подмножество полей:

```json
{"type": "purchase", "user_id": "u2", "properties": {"amount": 10}}
```

- `properties` заменяется целиком (не merge). Для очистки передайте `{}`.
- `If-Match: "<version>"` (или `?version=`) включает optimistic concurrency; при несовпадении — `412`.
- Без `If-Match` сервис сам повторяет CAS при конкурентных изменениях (до 5 раз), затем `409`.
- Ответ `200` + новый `ETag`.

### DELETE /v1/events/{id}

Soft-delete. `204`, идемпотентно (повторный delete тоже `204`). С `If-Match` несовпадение — `412`.

### GET /v1/events

Параметры:

| Параметр | Описание |
|---|---|
| `namespace` | по умолчанию `default` |
| `type` | точное совпадение |
| `user_id` | точное совпадение |
| `from` / `to` | RFC3339 или Unix seconds/milliseconds; `to` исключается |
| `limit` | по умолчанию 50, максимум 1000 |
| `offset` | смещение; `limit+offset` ограничен окном 10×max_limit |

Ответ:

```json
{"events": [{...}], "limit": 20, "offset": 0}
```

Сортировка: `timestamp DESC, id DESC`. Дубликаты Redis/ClickHouse схлопываются по id с выбором максимальной версии.

```bash
curl -G http://localhost:8080/v1/events \
  -H 'X-API-Key: dev-key' \
  --data-urlencode 'namespace=default' \
  --data-urlencode 'type=signup' \
  --data-urlencode 'from=2026-11-01T00:00:00Z' \
  --data-urlencode 'limit=50'
```

## Аналитика

### GET /v1/analytics/count

| Параметр | Описание |
|---|---|
| `namespace` | обязателен по смыслу; по умолчанию `default` |
| `type`, `user_id` | фильтры |
| `from`, `to` | временной диапазон (по умолчанию последние 24 часа) |
| `group_by` | `type` (default), `namespace`, `user_id` |
| `limit` | максимум групп, по умолчанию 100 |

```json
{
  "group_by": "type",
  "from": "2026-11-28T00:00:00Z",
  "to": "2026-11-29T00:00:00Z",
  "total": 1200,
  "rows": [
    {"key": "signup", "count": 800},
    {"key": "purchase", "count": 400}
  ],
  "pending_dirty": 3
}
```

- `pending_dirty` — сколько буферных записей наложено поверх ClickHouse.
- `total` — сумма всех групп, даже если `rows` обрезан `limit`.
- При dirty-очереди больше `analytics.max_dirty_overlay` — `503`, чтобы не отдать заведомо неполный результат.

## Ops

| Endpoint | Назначение |
|---|---|
| `GET /healthz` | liveness, всегда `200` |
| `GET /readyz` | `503` при недоступном Redis; `degraded` при недоступном ClickHouse |
| `GET /v1/health` | детально: версия, uptime, Redis, warehouse, flusher |
| `GET /v1/stats` | буфер + флашер + warehouse |
| `POST /v1/admin/flush` | принудительный drain |
| `GET /metrics` | Prometheus; требует ключ, если auth включён |

`/v1/stats`:

```json
{
  "status": "ok",
  "version": "0.1.0",
  "uptime_seconds": 42,
  "buffer": {"pending": 0, "hot": 12},
  "warehouse": {"type": "clickhouse", "ok": true, "error": ""},
  "flusher": {
    "running": true,
    "flushed_total": 100,
    "batches_total": 4,
    "errors_total": 0,
    "consecutive_errors": 0,
    "last_batch_size": 25,
    "last_success": "2026-11-29T14:00:00Z"
  }
}
```

## Ограничения тела и CORS

- Тело запроса ограничено `server.max_body_bytes` (по умолчанию 32 MiB).
- Неизвестные JSON-поля в event/patch отклоняются (`400`), чтобы ловить опечатки. `properties` — свободный объект.
- CORS настраивается `server.cors_origins`; при `*` заголовки выдаются без credentials.
