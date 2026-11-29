# Эксплуатация

## Запуск в production

1. Redis 7+ с AOF (`appendonly yes`, `appendfsync everysec`), отдельный logical DB или инстанс.
2. ClickHouse 23.2+ (лучше 24/25), желательно отдельный пользователь с правами на `CREATE TABLE` только если `auto_create=true`.
3. Запустите сервис с `config.yaml`; API-ключи обязательны.
4. TLS и rate limiting — на reverse proxy (nginx/traefik/cloud LB). Сервис ожидает обычный HTTP.
5. Проверьте `/readyz` и `/metrics`.

## Sizing и тюнинг

| Параметр | Ориентир |
|---|---|
| `flush.interval` | 5–60 с; меньше = меньше окно потери при падении Redis, больше = реже insert |
| `flush.batch_size` | 500–5000; зависит от размера событий и лимитов ClickHouse |
| `flush.max_batches` | 20; ограничивает работу одного прохода |
| `buffer.hot_retention` | 1–48 ч; больше = быстрее чтения свежих данных, больше RAM Redis |
| `analytics.max_dirty_overlay` | 10k–50k; при переполнении list/count вернут 503 |
| `clickhouse.use_final` | `true` для корректности; `false` только с фоновым `OPTIMIZE`/терпимостью к дублям |

Redis хранит hash на событие + 2 zset-записи. Оценка: ~0.5–2 КБ на событие (зависит от `properties`). При 1 млн событий/сутки и retention 24 ч планируйте несколько ГБ RAM с запасом.

ClickHouse: `ReplacingMergeTree` + `FINAL` на больших объёмах может быть дорогим. Варианты:
- увеличить `flush.interval`, чтобы `FINAL` реже видел много неслитых частей;
- использовать `SELECT ... FINAL` только для точечных чтений, а для дашбордов — отдельные materialized views/агрегаты;
- включить фоновые `OPTIMIZE` (осторожно) или перейти на `AggregatingMergeTree` для агрегатов.

## Метрики

`GET /metrics` (Prometheus):

```
rdatabase_http_requests_total{method,route,status}
rdatabase_http_inflight
rdatabase_buffer_pending
rdatabase_buffer_hot
rdatabase_buffer_oldest_pending_timestamp_seconds
rdatabase_buffer_up
rdatabase_flush_running
rdatabase_flushed_events_total
rdatabase_flush_batches_total
rdatabase_flush_errors_total
rdatabase_flush_consecutive_errors
rdatabase_flush_last_success_timestamp_seconds
rdatabase_flush_last_error_timestamp_seconds
rdatabase_flush_next_retry_timestamp_seconds
rdatabase_build_info
```

Алерты:

- `rdatabase_buffer_pending > N` 10 минут — флаш не успевает или ClickHouse недоступен.
- `rdatabase_flush_consecutive_errors > 3` — смотреть `/v1/stats` и логи.
- `rdatabase_buffer_up == 0` — Redis недоступен, запись не работает.
- `rdatabase_buffer_oldest_pending_timestamp_seconds` старше 2× интервала — задержка флаша.

## Runbook

### ClickHouse недоступен

Симптомы: `warehouse_ok=false`, растёт `buffer_pending`, ошибки `flush`.

Действия:
1. Проверить `curl $CLICKHOUSE/ping`.
2. Проверить креды/сеть/диск.
3. Не перезапускайте Redis: очередь durable.
4. После восстановления флашер сам догонит; при необходимости `POST /v1/admin/flush`.

### Redis недоступен

Симптомы: `/readyz` 503, запись 503, `buffer_up=0`.

Действия:
1. Восстановить Redis из AOF/RDB.
2. Если Redis потерян — потеряны только неслитые события; исторические данные в ClickHouse целы.
3. Проверить, что новый Redis пуст или содержит ожидаемый prefix; сервис не делает flush БД.

### Флаш «застрял»

1. `/v1/stats` → `flusher.last_error_text`, `next_retry`.
2. Проверить lock `rdb:flush:lock` (TTL); при падении инстанса он истечёт.
3. Проверить, что таблица существует (`SHOW TABLES FROM rdatabase`).
4. Ручной flush.

### Дубликаты в ClickHouse

До слияния частей `ReplacingMergeTree` может физически хранить несколько версий. Это нормально; запросы с `FINAL` и `is_deleted=0` возвращают одну актуальную строку. Не делайте `SELECT count()` без `FINAL` для точных цифр.

## Бэкапы

- **Redis**: AOF + периодический RDB. При потере — теряются только dirty-события.
- **ClickHouse**: `BACKUP`/`clickhouse-backup` или снапшоты диска. TTL удаляет старые события безвозвратно.
- **Конфиг**: храните `config.yaml`/секреты вне репозитория.

## Обновление

1. Остановите инстанс (SIGTERM) — он дренит HTTP, останавливает flusher, делает финальный flush.
2. Замените бинарь/образ.
3. Запустите; `auto_create` идемпотентен.
4. Проверьте `/readyz`, `/v1/stats`.

Схема ClickHouse при обновлении не мигрируется автоматически (только `CREATE IF NOT EXISTS`). Новые колонки добавляйте отдельной миграцией.

## Multi-instance

- Все инстансы должны смотреть в один Redis primary.
- Flush lock гарантирует одного активного флашера; duplicate inserts безопасны.
- API stateless; можно за LB.
- Не запускайте несколько версий с разной схемой одновременно.
