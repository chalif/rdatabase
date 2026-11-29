<?php

declare(strict_types=1);

namespace RDatabase;

use DateTimeInterface;
use DateTimeImmutable;
use DateTimeZone;
use JsonException;

/**
 * Dependency-free (ext-curl) client for rdatabase.
 *
 * API responses are returned as associative arrays so callers can use them
 * without an extra DTO layer.
 */
final class Client
{
    private string $baseUrl;
    private ?string $apiKey;
    private ?string $namespace;
    private int $timeout;

    public function __construct(
        string $baseUrl = 'http://localhost:8080',
        ?string $apiKey = null,
        ?string $namespace = null,
        int $timeout = 15,
    ) {
        $baseUrl = rtrim($baseUrl, '/');
        if (!preg_match('#^https?://#i', $baseUrl)) {
            throw new \InvalidArgumentException("Invalid base URL: {$baseUrl}");
        }
        $this->baseUrl = $baseUrl;
        $this->apiKey = $apiKey;
        $this->namespace = $namespace;
        $this->timeout = $timeout;
    }

    /**
     * @param array<string, mixed> $properties
     * @return array<string, mixed>
     */
    public function capture(
        string $type,
        ?string $userId = null,
        array $properties = [],
        ?string $id = null,
        ?DateTimeInterface $timestamp = null,
        ?string $namespace = null,
    ): array {
        $payload = ['type' => $type, 'properties' => $properties];
        if ($userId !== null && $userId !== '') {
            $payload['user_id'] = $userId;
        }
        if ($id !== null && $id !== '') {
            $payload['id'] = $id;
        }
        if ($timestamp !== null) {
            $payload['timestamp'] = self::formatTime($timestamp);
        }
        $ns = $namespace ?? $this->namespace;
        if ($ns !== null && $ns !== '') {
            $payload['namespace'] = $ns;
        }
        return $this->request('POST', '/v1/events', body: $payload);
    }

    /**
     * @param list<array<string, mixed>> $events
     * @return array<string, mixed>
     */
    public function captureBatch(array $events): array
    {
        foreach ($events as &$event) {
            if (isset($event['userId']) && !isset($event['user_id'])) {
                $event['user_id'] = $event['userId'];
                unset($event['userId']);
            }
            if ($this->namespace !== null && !isset($event['namespace'])) {
                $event['namespace'] = $this->namespace;
            }
        }
        unset($event);
        return $this->request('POST', '/v1/events/batch', body: ['events' => $events]);
    }

    /** @return array<string, mixed> */
    public function get(string $id): array
    {
        return $this->request('GET', '/v1/events/' . rawurlencode($id));
    }

    /**
     * @param array<string, mixed> $patch
     * @return array<string, mixed>
     */
    public function update(string $id, array $patch, ?int $version = null): array
    {
        if (isset($patch['userId']) && !isset($patch['user_id'])) {
            $patch['user_id'] = $patch['userId'];
            unset($patch['userId']);
        }
        $headers = [];
        if ($version !== null) {
            $headers[] = 'If-Match: "' . $version . '"';
        }
        return $this->request('PATCH', '/v1/events/' . rawurlencode($id), body: $patch, headers: $headers);
    }

    public function delete(string $id, ?int $version = null): void
    {
        $headers = [];
        if ($version !== null) {
            $headers[] = 'If-Match: "' . $version . '"';
        }
        $this->request('DELETE', '/v1/events/' . rawurlencode($id), headers: $headers);
    }

    /**
     * @param array{namespace?: string, type?: string, user_id?: string, from?: DateTimeInterface|string, to?: DateTimeInterface|string, limit?: int, offset?: int} $params
     * @return array<string, mixed>
     */
    public function listEvents(array $params = []): array
    {
        return $this->request('GET', '/v1/events', query: $this->query($params));
    }

    /**
     * @param array{namespace?: string, type?: string, user_id?: string, from?: DateTimeInterface|string, to?: DateTimeInterface|string, group_by?: string, limit?: int} $params
     * @return array<string, mixed>
     */
    public function count(array $params = []): array
    {
        return $this->request('GET', '/v1/analytics/count', query: $this->query($params));
    }

    /** @return array<string, mixed> */
    public function flush(): array
    {
        return $this->request('POST', '/v1/admin/flush');
    }

    /**
     * @param array<string, mixed> $params
     * @return array<string, string>
     */
    private function query(array $params): array
    {
        $query = [];
        $namespace = $params['namespace'] ?? $this->namespace;
        if ($namespace !== null && $namespace !== '') {
            $query['namespace'] = (string) $namespace;
        }
        foreach (['type', 'user_id', 'group_by'] as $key) {
            if (isset($params[$key]) && $params[$key] !== '') {
                $query[$key] = (string) $params[$key];
            }
        }
        foreach (['from', 'to'] as $key) {
            if (isset($params[$key])) {
                $value = $params[$key];
                $query[$key] = $value instanceof DateTimeInterface ? self::formatTime($value) : (string) $value;
            }
        }
        foreach (['limit', 'offset'] as $key) {
            if (isset($params[$key])) {
                $query[$key] = (string) (int) $params[$key];
            }
        }
        return $query;
    }

    /**
     * @param array<string, mixed>|null $body
     * @param list<string> $headers
     * @return array<string, mixed>
     */
    private function request(string $method, string $path, ?array $body = null, array $headers = [], array $query = []): array
    {
        $url = $this->baseUrl . $path;
        if ($query !== []) {
            $url .= '?' . http_build_query($query, '', '&', PHP_QUERY_RFC3986);
        }
        $requestHeaders = ['Accept: application/json', 'User-Agent: rdatabase-php-sdk/0.1.0'];
        if ($this->apiKey !== null && $this->apiKey !== '') {
            $requestHeaders[] = 'X-API-Key: ' . $this->apiKey;
        }
        $payload = null;
        if ($body !== null) {
            try {
                $payload = json_encode($body, JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES);
            } catch (JsonException $e) {
                throw new RDatabaseException(0, 'encode_error', 'Cannot encode request: ' . $e->getMessage());
            }
            $requestHeaders[] = 'Content-Type: application/json';
        }
        $requestHeaders = array_merge($requestHeaders, $headers);

        $curl = curl_init();
        if ($curl === false) {
            throw new RDatabaseException(0, 'network_error', 'curl_init failed');
        }
        curl_setopt_array($curl, [
            CURLOPT_URL => $url,
            CURLOPT_CUSTOMREQUEST => $method,
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_TIMEOUT => $this->timeout,
            CURLOPT_CONNECTTIMEOUT => min(5, $this->timeout),
            CURLOPT_HTTPHEADER => $requestHeaders,
            CURLOPT_FOLLOWLOCATION => false,
        ]);
        if ($payload !== null) {
            curl_setopt($curl, CURLOPT_POSTFIELDS, $payload);
        }
        $raw = curl_exec($curl);
        if ($raw === false) {
            $message = curl_error($curl);
            throw new RDatabaseException(0, 'network_error', 'Network error: ' . $message);
        }
        $status = (int) curl_getinfo($curl, CURLINFO_RESPONSE_CODE);

        if ($status === 204 || $raw === '') {
            if ($status >= 400) {
                throw new RDatabaseException($status, 'http_error', "HTTP {$status}");
            }
            return [];
        }
        try {
            $decoded = json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
        } catch (JsonException) {
            $decoded = null;
        }
        if ($status < 200 || $status >= 300) {
            $error = is_array($decoded) && isset($decoded['error']) && is_array($decoded['error']) ? $decoded['error'] : [];
            $message = isset($error['message']) ? (string) $error['message'] : trim($raw);
            if ($message === '') {
                $message = "HTTP {$status}";
            }
            throw new RDatabaseException(
                $status,
                (string) ($error['code'] ?? 'http_error'),
                $message,
                isset($error['field']) ? (string) $error['field'] : null,
                is_array($decoded) && isset($decoded['request_id']) ? (string) $decoded['request_id'] : null,
            );
        }
        if (!is_array($decoded)) {
            throw new RDatabaseException($status, 'decode_error', 'Response is not valid JSON');
        }
        return $decoded;
    }

    private static function formatTime(DateTimeInterface $time): string
    {
        $utc = (new DateTimeImmutable('@' . $time->getTimestamp()))
            ->setTimezone(new DateTimeZone('UTC'));
        $micros = $time->format('u');
        return $utc->format('Y-m-d\TH:i:s') . '.' . $micros . 'Z';
    }
}
