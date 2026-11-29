# rdatabase Ruby SDK

Ruby 2.6+, без зависимостей.

```bash
gem build rdatabase.gemspec
gem install rdatabase-0.1.0.gem
# или из исходников: ruby -Ilib ...
```

```ruby
require "rdatabase"

client = RDatabase::Client.new(
  base_url: "http://localhost:8080",
  api_key: "dev-key",
  namespace: "default"
)

event = client.capture(
  "signup",
  user_id: "u1",
  properties: { plan: "pro" },
  timestamp: Time.now.utc
)

updated = client.update(event["id"], { properties: { plan: "enterprise" } }, version: event["version"])
page = client.list_events(type: "signup", limit: 20)
stats = client.count(group_by: "type")
client.delete(event["id"], version: updated["version"])
client.flush
```

Методы: `capture`, `capture_batch`, `get`, `update`, `delete`, `list_events`, `count`, `flush`.

Ошибки: `RDatabase::Error` с `status`, `code`, `field`, `request_id`.

Тесты:

```bash
cd sdk/ruby
gem install webrick --no-document   # only for the WEBrick test server
ruby -Ilib test/test_client.rb
```
