"""Typed models returned by the rdatabase Python client."""

from __future__ import annotations

from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any, Dict, List, Optional


def parse_time(value: str) -> datetime:
    """Parse the server's RFC3339 timestamps (with nanoseconds)."""
    if value.endswith("Z"):
        value = value[:-1] + "+00:00"
    try:
        parsed = datetime.fromisoformat(value)
    except ValueError:
        # Python 3.9 does not accept every RFC3339 fractional form; fall back
        # to the seconds part rather than failing a whole response.
        parsed = datetime.fromisoformat(value.split(".")[0] + "+00:00")
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return parsed.astimezone(timezone.utc)


def format_time(value: datetime | str | None) -> Optional[str]:
    if value is None:
        return None
    if isinstance(value, str):
        return value
    if value.tzinfo is None:
        value = value.replace(tzinfo=timezone.utc)
    return value.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")


@dataclass
class Event:
    id: str
    namespace: str
    type: str
    timestamp: datetime
    properties: Dict[str, Any] = field(default_factory=dict)
    version: int = 1
    user_id: str = ""
    deleted: bool = False
    received_at: Optional[datetime] = None
    updated_at: Optional[datetime] = None

    @classmethod
    def from_dict(cls, data: Dict[str, Any]) -> "Event":
        return cls(
            id=data["id"],
            namespace=data.get("namespace", ""),
            type=data.get("type", ""),
            user_id=data.get("user_id", ""),
            timestamp=parse_time(data["timestamp"]),
            properties=data.get("properties") or {},
            version=int(data.get("version", 1)),
            deleted=bool(data.get("deleted", False)),
            received_at=parse_time(data["received_at"]) if data.get("received_at") else None,
            updated_at=parse_time(data["updated_at"]) if data.get("updated_at") else None,
        )


@dataclass
class EventInput:
    event_type: str
    user_id: str = ""
    properties: Optional[Dict[str, Any]] = None
    event_id: Optional[str] = None
    namespace: Optional[str] = None
    timestamp: Optional[datetime | str] = None

    def to_payload(self) -> Dict[str, Any]:
        payload: Dict[str, Any] = {"type": self.event_type}
        if self.user_id:
            payload["user_id"] = self.user_id
        if self.properties is not None:
            payload["properties"] = self.properties
        if self.event_id:
            payload["id"] = self.event_id
        if self.namespace:
            payload["namespace"] = self.namespace
        if self.timestamp is not None:
            payload["timestamp"] = format_time(self.timestamp)
        return payload


@dataclass
class ListResult:
    events: List[Event]
    limit: int
    offset: int

    @classmethod
    def from_dict(cls, data: Dict[str, Any]) -> "ListResult":
        return cls(
            events=[Event.from_dict(e) for e in data.get("events") or []],
            limit=int(data.get("limit", 0)),
            offset=int(data.get("offset", 0)),
        )


@dataclass
class GroupCount:
    key: str
    count: int


@dataclass
class CountResult:
    group_by: str
    from_time: datetime
    to_time: datetime
    total: int
    rows: List[GroupCount]
    pending_dirty: int = 0

    @classmethod
    def from_dict(cls, data: Dict[str, Any]) -> "CountResult":
        return cls(
            group_by=data.get("group_by", "type"),
            from_time=parse_time(data["from"]),
            to_time=parse_time(data["to"]),
            total=int(data.get("total", 0)),
            rows=[GroupCount(key=r["key"], count=int(r["count"])) for r in data.get("rows") or []],
            pending_dirty=int(data.get("pending_dirty", 0)),
        )
