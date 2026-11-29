# SDKs

| Язык / платформа | Каталог | Транспорт | Зависимости |
|---|---|---|---|
| Go | [`go`](go) | `net/http` | нет |
| Node.js / TypeScript | [`node`](node) | `fetch` | нет (Node 18+) |
| Python | [`python`](python) | `urllib` | нет (3.10+) |
| PHP | [`php`](php) | curl | ext-curl, ext-json |
| Ruby | [`ruby`](ruby) | `net/http` | нет |
| Kotlin / Android | [`kotlin`](kotlin) | OkHttp | OkHttp, org.json |
| Swift / iOS | [`swift`](swift) | URLSession | нет (iOS 15+/macOS 12+) |

Все клиенты используют один HTTP API и поддерживают:

- `capture` / `captureBatch`
- `get`
- `update` с `If-Match`
- `delete`
- `list` с фильтрами и пагинацией
- `count` с `group_by`
- `flush` (админский принудительный сброс)

Общие правила:

- API-ключ передаётся в `X-API-Key`.
- `namespace` клиента подставляется в записи и запросы, если не передан явно.
- Время — RFC3339. В Go/Python можно передавать `time.Time`/`datetime`; в остальных SDK — строку.
- Ошибки содержат `status`, `code`, `message`, `field?`, `requestId?`.
- `update`/`delete` принимают версию для optimistic concurrency.

Подробнее: [`../docs/SDK.md`](../docs/SDK.md).
