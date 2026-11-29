-- The service creates this schema automatically when clickhouse.auto_create=true.
-- Apply manually when auto_create=false or when provisioning through a DBA.
CREATE DATABASE IF NOT EXISTS rdatabase;

CREATE TABLE IF NOT EXISTS rdatabase.events
(
    id          String,
    namespace   LowCardinality(String),
    type        LowCardinality(String),
    user_id     String,
    timestamp   DateTime64(3, 'UTC'),
    received_at DateTime64(3, 'UTC'),
    updated_at  DateTime64(3, 'UTC'),
    version     UInt64,
    is_deleted  UInt8,
    properties  String
)
ENGINE = ReplacingMergeTree(version)
PARTITION BY toYYYYMM(received_at)
ORDER BY id
TTL toDateTime(timestamp) + INTERVAL 90 DAY DELETE;
