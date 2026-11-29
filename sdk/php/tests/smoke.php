<?php

declare(strict_types=1);

/**
 * Live smoke test. Start the server and run:
 *
 *   RDATABASE_URL=http://localhost:8080 RDATABASE_KEY=dev-key php tests/smoke.php
 *
 * Without RDATABASE_URL the script exits successfully, so `composer test`
 * remains useful as a syntax/install check.
 */

$autoload = __DIR__ . '/../vendor/autoload.php';
if (is_file($autoload)) {
    require $autoload;
} else {
    require __DIR__ . '/../src/RDatabaseException.php';
    require __DIR__ . '/../src/Client.php';
}

$base = getenv('RDATABASE_URL') ?: '';
$key = getenv('RDATABASE_KEY') ?: '';
if ($base === '') {
    fwrite(STDERR, "RDATABASE_URL is not set; skipping live PHP smoke test.\n");
    exit(0);
}

use RDatabase\Client;

$client = new Client($base, $key !== '' ? $key : null, 'php-smoke');
$type = 'php_smoke_' . bin2hex(random_bytes(3));
$event = $client->capture($type, userId: 'u1', properties: ['ok' => true]);
assert(isset($event['id']));
$updated = $client->update($event['id'], ['properties' => ['ok' => false]], $event['version']);
assert($updated['version'] === $event['version'] + 1);
$page = $client->listEvents(['type' => $type, 'limit' => 10]);
assert(count($page['events']) >= 1);
$count = $client->count(['group_by' => 'type']);
assert(isset($count['total']));
$client->delete($event['id'], $updated['version']);
echo "PHP SDK smoke OK\n";
