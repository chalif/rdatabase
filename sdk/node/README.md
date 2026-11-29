# @rdatabase/sdk (Node.js / TypeScript)

Node.js 18+, ESM, zero dependencies.

```bash
npm install @rdatabase/sdk
# локально из репозитория:
npm install ../sdk/node
```

```js
import { RDatabaseClient, RDatabaseError } from "@rdatabase/sdk";

const client = new RDatabaseClient({
  baseUrl: "http://localhost:8080",
  apiKey: "dev-key",
  namespace: "default",
});

const event = await client.capture({
  type: "signup",
  userId: "u1",                 // alias for user_id
  properties: { plan: "pro" },
  timestamp: new Date().toISOString(),
});

const updated = await client.update(event.id, { properties: { plan: "enterprise" } }, event.version);

const page = await client.list({ type: "signup", from: new Date("2026-11-01"), limit: 20 });
const stats = await client.count({ groupBy: "type", limit: 10 });

await client.delete(event.id, updated.version);
await client.flush();
```

## Поведение

- Входные объекты могут использовать `userId` или `user_id`; клиент нормализует в API-поле `user_id`.
- Ответы сохраняют snake_case API (`user_id`, `received_at`).
- `update`/`delete` передают версию как `If-Match`.
- `RDatabaseError`: `status`, `code`, `field`, `requestId`.
- `captureBatch` возвращает `{ events: Event[] }`.
- Таймаут по умолчанию 15 с, настраивается `timeoutMs`.

Типы: `index.d.ts`.

Тесты:

```bash
cd sdk/node && npm test
```
