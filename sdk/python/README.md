# rdatabase Python SDK

Python 3.10+, без зависимостей.

```bash
pip install -e sdk/python
```

```python
from datetime import datetime, timezone
from rdatabase import Client, RDatabaseError

client = Client(
    "http://localhost:8080",
    api_key="dev-key",
    namespace="default",
)

event = client.capture(
    "signup",
    user_id="u1",
    properties={"plan": "pro"},
    timestamp=datetime.now(timezone.utc),
)

updated = client.update(event.id, {"properties": {"plan": "enterprise"}}, version=event.version)

page = client.list_events(
    event_type="signup",
    start=datetime(2026, 11, 1, tzinfo=timezone.utc),
    limit=20,
)
stats = client.count(group_by="type")
client.delete(event.id, version=updated.version)
client.flush()
```

## API

- `capture(event_type, *, user_id, properties, event_id, timestamp, namespace) -> Event`
- `capture_batch(events) -> list[Event]`
- `get(event_id) -> Event`
- `update(event_id, patch, *, version) -> Event`
- `delete(event_id, *, version) -> None`
- `list_events(*, namespace, event_type, user_id, start, end, limit, offset) -> ListResult`
- `count(*, namespace, event_type, user_id, start, end, group_by, limit) -> CountResult`
- `flush() -> dict`

`RDatabaseError` содержит `status`, `code`, `message`, `field`, `request_id`.

Тесты:

```bash
cd sdk/python && python3 -m unittest discover -s tests -v
```
