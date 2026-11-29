<?php

declare(strict_types=1);

namespace RDatabase;

use RuntimeException;

/**
 * Non-2xx API response (status > 0) or a transport failure (status 0).
 */
final class RDatabaseException extends RuntimeException
{
    public function __construct(
        public readonly int $status,
        public readonly string $errorCode,
        string $message,
        public readonly ?string $field = null,
        public readonly ?string $requestId = null,
    ) {
        parent::__construct($message, $status);
    }
}
