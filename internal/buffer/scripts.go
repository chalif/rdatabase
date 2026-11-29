package buffer

import "github.com/redis/go-redis/v9"

// All multi-key mutations are Lua scripts so an event hash, the time index and
// the dirty queue can never disagree, even if the process dies mid-write.
//
// Layout (prefix defaults to "rdb"):
//
//	rdb:event:<id>  HASH  data, version, state, ts, dirty, updated_at
//	rdb:ids         ZSET  member=event id, score=event timestamp in ms
//	rdb:dirty       ZSET  member=event id, score=last update in ms
//
// The design targets a single Redis primary (or Sentinel). Redis Cluster is not
// supported because range queries and multi-key scripts would need hash tags,
// which make the time index impossible to query globally.

const createLua = `
local prefix = ARGV[1]
for i = 1, #KEYS do
  if redis.call('EXISTS', KEYS[i]) == 1 then
    return i
  end
end
for i = 1, #KEYS do
  local off = 1 + (i - 1) * 4
  local id = ARGV[off + 1]
  local ts = ARGV[off + 2]
  local data = ARGV[off + 3]
  local updated = ARGV[off + 4]
  redis.call('HSET', KEYS[i],
    'data', data,
    'version', '1',
    'state', 'active',
    'ts', ts,
    'dirty', '1',
    'updated_at', updated)
  redis.call('ZADD', prefix .. ':ids', ts, id)
  redis.call('ZADD', prefix .. ':dirty', updated, id)
end
return 0
`

// upsertScript implements compare-and-swap on version. If the hash is absent,
// the write is allowed (the caller read an older version from ClickHouse), which
// is what makes updates of already-flushed events possible.
const upsertLua = `
local expected = ARGV[1]
local new_version = ARGV[2]
local data = ARGV[3]
local ts = ARGV[4]
local state = ARGV[5]
local now = ARGV[6]
local id = ARGV[7]
local current = redis.call('HGET', KEYS[1], 'version')
if current and current ~= expected then
  return 0
end
redis.call('HSET', KEYS[1],
  'data', data,
  'version', new_version,
  'state', state,
  'ts', ts,
  'dirty', '1',
  'updated_at', now)
redis.call('ZADD', KEYS[2], ts, id)
redis.call('ZADD', KEYS[3], now, id)
return 1
`

const markFlushedLua = `
if redis.call('HGET', KEYS[1], 'version') ~= ARGV[1] then
  return 0
end
if redis.call('HGET', KEYS[1], 'state') == 'deleted' then
  redis.call('DEL', KEYS[1])
  redis.call('ZREM', KEYS[2], ARGV[2])
else
  redis.call('HSET', KEYS[1], 'dirty', '0')
end
redis.call('ZREM', KEYS[3], ARGV[2])
return 1
`

const cleanupLua = `
local version = redis.call('HGET', KEYS[1], 'version')
if not version then
  redis.call('ZREM', KEYS[2], ARGV[2])
  return 1
end
if version ~= ARGV[1] then
  return 0
end
if redis.call('HGET', KEYS[1], 'dirty') ~= '0' then
  return 0
end
redis.call('DEL', KEYS[1])
redis.call('ZREM', KEYS[2], ARGV[2])
return 1
`

const releaseLockLua = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`

var (
	createScript      = redis.NewScript(createLua)
	upsertScript      = redis.NewScript(upsertLua)
	cleanupScript     = redis.NewScript(cleanupLua)
	releaseLockScript = redis.NewScript(releaseLockLua)
)
