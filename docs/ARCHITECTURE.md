# Архитектура

## Компоненты

| Слой | Пакет | Ответственность |
|---|---|---|
| HTTP | `internal/api` | маршрутизация, auth, CORS, лимиты тела, ошибки, Prometheus |
| Сервис | `internal/service` | CRUD-семантика, merge чтений, аналитика, валидация фильтров |
| Буфер | `internal/buffer` | Redis hash + sorted sets, атомарные Lua-операции, CAS по версии |
| Флашер | `internal/flusher` | периодический drain, distributed lock, backoff, метрики |
| Хранилище | `internal/warehouse` | интерфейс; ClickHouse HTTP и in-memory реализации |
| Конфиг | `internal/config` | YAML + env, валидация |
| Сборка | `internal/app` | подключения, schema ensure, cleanup, graceful shutdown |

## Модель события

```json
{
  "id": "uuid или клиентский id",
  "namespace": "default",
  "type": "signup",
  "user_id": "u1",
  "timestamp": "2026-11-29T12:00:00Z",
  "properties": {"plan": "pro"},
  "version": 1,
  "deleted": false,
  "received_at": "...",
  "updated_at": "..."
}
```

- `id` — глобально уникален, неизменяем.
- `version` — монотонно растёт при каждом update/delete; основа ETag, CAS и дедупликации.
- `timestamp` — время события (может быть backfill); `received_at` — время приёма, не меняется.
- `deleted` — soft-delete tombstone.

## Redis layout

```
rdb:event:<id>   HASH   data=<json>, version, state=active|deleted,
                        ts=<unix ms>, dirty=0|1, updated_at=<unix ms>
rdb:ids          ZSET   member=id, score=event timestamp ms
rdb:dirty        ZSET   member=id, score=last update ms
rdb:flush:lock   STRING distributed lock with random token + TTL
```

Все мутации, затрагивающие hash и оба ZSET, выполняются в Lua: не бывает состояния, где событие записано, но отсутствует в индексе или dirty-очереди.

### Создание

`rdb:event:<id>` проверяются на существование, затем одной транзакцией пишутся hash, `ids`, `dirty`. Батч — один скрипт: либо все события, либо ни одного.

### Обновление

1. Сервис читает актуальную версию (Redis, при отсутствии — ClickHouse).
2. Применяет patch, получает `version+1`.
3. `Upsert` сравнивает текущую версию с ожидаемой; при конфликте — retry (до 5 раз) или `412`, если клиент передал `If-Match`.
4. Запись попадает в `dirty` и остаётся там до успешного флаша.

### Удаление

Пишется tombstone с `version+1`, `state=deleted`, `dirty=1`. После успешного флаша hash и `ids` удаляются; tombstone остаётся в ClickHouse до TTL. Это даёт `404` и защиту от «воскрешения» клиентского id.

### Вытеснение (hot retention)

Раз в `buffer.cleanup_interval`:

- берутся id из `ids` со score старше `now - hot_retention`;
- удаляются только записи с `dirty=0` и неизменившейся версией (Lua CAS).

Грязные записи не удаляются никогда, даже если ClickHouse лежит сутками. Чистые старые события удаляются из Redis и далее читаются из ClickHouse.

## Флаш

1. `SET NX PX` на `rdb:flush:lock` — только один инстанс флашит в данный момент. TTL ограничивает последствия падения; повторная вставка безопасна.
2. `ZRANGE rdb:dirty` — пачка id (по возрастанию `updated_at`).
3. `HGETALL` пачкой; события декодируются.
4. `INSERT INTO ... FORMAT JSONEachRow` в ClickHouse.
5. Для каждого события Lua CAS: если версия не изменилась, `ZREM dirty` и `dirty=0`; для tombstone — `DEL` hash и `ZREM ids`.

Если между шагами 3 и 5 случился update, версия не совпадёт, и запись останется dirty для следующего прохода. Дублирующие вставки безвредны благодаря `ReplacingMergeTree(version)`.

При ошибке:
- dirty-очередь остаётся нетронутой;
- экспоненциальный backoff с потолком `flush.max_backoff`;
- ошибка видна в `/v1/stats` и метриках;
- ручной `POST /v1/admin/flush` обходит ожидание backoff.

## ClickHouse

```sql
ENGINE = ReplacingMergeTree(version)
PARTITION BY toYYYYMM(received_at)
ORDER BY id
TTL toDateTime(timestamp) + INTERVAL N DAY DELETE
```

- `PARTITION BY received_at` (иммутабельное поле), чтобы update не создавал дубликаты в разных партициях.
- `ORDER BY id` — дедупликация по id.
- `FINAL` в чтениях обязателен для корректной последней версии; `use_final: false` — только для осознанного компромисса.
- `is_deleted` не передан вторым аргументом `ReplacingMergeTree`: tombstones должны быть видимы `Get` для проверки уникальности клиентских id и для запрета воскрешения. Активные запросы фильтруют `is_deleted=0`.
- `properties` хранится как JSON-строка: схема событий произвольная; для тяжёлой аналитики можно добавить MATERIALIZED-колонки/JSONExtract.

## Чтение

### Get по id

Redis (включая tombstone) → ClickHouse `FINAL WHERE id=...`. Если Redis недоступен, допускается чтение из ClickHouse.

### List

1. Redis: последние `limit+offset` кандидатов по `ids` (с фильтрацией в приложении).
2. Redis: **все** dirty-события (до `max_dirty_overlay`). Их id исключаются из запроса в ClickHouse.
3. ClickHouse: страница с `NOT IN (dirty ids)`, `FINAL`.
4. Merge по id с выбором максимальной версии; tombstone скрывает запись; фильтр применяется к актуальной версии.
5. Сортировка по `timestamp DESC, id DESC`, затем offset/limit.

Почему исключаются все dirty-id: update мог изменить `type`/`namespace`/`timestamp`, и старая строка в ClickHouse уже не совпадает с текущим фильтром — дедупликации по id недостаточно.

### Count

Аналогично: агрегат ClickHouse по фильтру с `NOT IN (all dirty ids)` + агрегация актуальных dirty-событий в памяти. `total` — сумма всех групп до обрезки `limit`.

## Отказоустойчивость

| Сбой | Запись | Get | List/Count | Флаш |
|---|---|---|---|---|
| ClickHouse недоступен | работает (Redis) | Redis | 503 (нет полной истории) | retry с backoff |
| Redis недоступен | 503 | CH, если есть | count 503; list — CH-only | невозможен |
| Инстанс упал после insert | — | — | — | повторная вставка идемпотентна |
| Инстанс упал после insert до mark | — | — | — | duplicate insert, dedupe по version |
| Lock протух | — | — | — | второй инстанс может вставить дубликат; dedupe спасает |

## Масштабирование

- Несколько API-инстансов: безопасно; версия и lock живут в Redis.
- Redis: standalone/Sentinel; Cluster не поддержан.
- ClickHouse: одна таблица; при необходимости — distributed table/шардирование по `cityHash64(id)` (потребует изменить схему и запросы).
- Горизонтальный flusher: один активный благодаря lock; остальные пропускают тик.

## Границы консистентности

- API гарантирует read-your-writes для одного и того же инстанса и для всех инстансов, читающих тот же Redis.
- После ответа `204` на delete событие не появится в API.
- Аналитика может вернуть 503, если dirty-очередь больше `analytics.max_dirty_overlay`: это защита от неполного ответа.
- Прямая запись в ClickHouse в обход API не поддерживается (Redis не узнает о версии).
