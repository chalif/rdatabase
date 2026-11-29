# rdatabase PHP SDK

PHP 8.1+, ext-curl, ext-json.

```bash
composer require rdatabase/sdk
# локально:
composer config repositories.rdatabase path ../sdk/php
composer require rdatabase/sdk:@dev
```

```php
<?php
require 'vendor/autoload.php';

use RDatabase\Client;
use RDatabase\RDatabaseException;

$client = new Client('http://localhost:8080', 'dev-key', 'default');

$event = $client->capture(
    'signup',
    userId: 'u1',
    properties: ['plan' => 'pro'],
    timestamp: new DateTimeImmutable('2026-11-29T12:00:00Z'),
);

$updated = $client->update($event['id'], ['properties' => ['plan' => 'enterprise']], $event['version']);
$page = $client->listEvents(['type' => 'signup', 'limit' => 20]);
$stats = $client->count(['group_by' => 'type']);
$client->delete($event['id'], $updated['version']);
$client->flush();
```

Методы:

- `capture(string $type, ?string $userId, array $properties, ?string $id, ?DateTimeInterface $timestamp, ?string $namespace): array`
- `captureBatch(array $events): array`
- `get(string $id): array`
- `update(string $id, array $patch, ?int $version): array`
- `delete(string $id, ?int $version): void`
- `listEvents(array $params): array`
- `count(array $params): array`
- `flush(): array`

Ошибка: `RDatabase\RDatabaseException` (`status`, `errorCode`, `field`, `requestId`). Ответы — ассоциативные массивы.

Проверка синтаксиса: `find src -name '*.php' -exec php -l {} \;`.

Live smoke: `RDATABASE_URL=http://localhost:8080 RDATABASE_KEY=dev-key php tests/smoke.php`.
