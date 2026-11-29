"""Synchronous, dependency-free client for the rdatabase API."""

from __future__ import annotations

import json
import socket
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime
from typing import Any, Dict, List, Optional, Sequence, Union

from .errors import RDatabaseError
from .models import CountResult, Event, EventInput, ListResult, format_time

JSON = Dict[str, Any]


class Client:
    """Client for one rdatabase deployment.

    Args:
        base_url: Server root, for example ``http://localhost:8080``.
        api_key: Value for the ``X-API-Key`` header.
        namespace: Default namespace automatically added to writes and queries.
        timeout: Per-request timeout in seconds.
    """

    def __init__(
        self,
        base_url: str = "http://localhost:8080",
        api_key: Optional[str] = None,
        namespace: Optional[str] = None,
        timeout: float = 15.0,
    ) -> None:
        self.base_url = base_url.rstrip("/")
        if not self.base_url.startswith(("http://", "https://")):
            raise ValueError(f"invalid base_url: {base_url!r}")
        self.api_key = api_key
        self.namespace = namespace
        self.timeout = timeout

    def capture(
        self,
        event_type: str,
        *,
        user_id: Optional[str] = None,
        properties: Optional[JSON] = None,
        event_id: Optional[str] = None,
        timestamp: Optional[datetime | str] = None,
        namespace: Optional[str] = None,
    ) -> Event:
        """Create one event."""
        payload = EventInput(
            event_type=event_type,
            user_id=user_id or "",
            properties=properties,
            event_id=event_id,
            namespace=namespace or self.namespace,
            timestamp=timestamp,
        ).to_payload()
        return Event.from_dict(self._request("POST", "/v1/events", body=payload))

    def capture_batch(
        self, events: Sequence[Union[EventInput, JSON]]
    ) -> List[Event]:
        """Atomically create a batch of events (max 500)."""
        payloads: List[JSON] = []
        for event in events:
            if isinstance(event, EventInput):
                payload = event.to_payload()
                if not payload.get("namespace") and self.namespace:
                    payload["namespace"] = self.namespace
            else:
                payload = dict(event)
                if "type" not in payload and "event_type" in payload:
                    payload["type"] = payload.pop("event_type")
                if not payload.get("namespace") and self.namespace:
                    payload["namespace"] = self.namespace
            payloads.append(payload)
        data = self._request("POST", "/v1/events/batch", body={"events": payloads})
        return [Event.from_dict(e) for e in data.get("events") or []]

    def get(self, event_id: str) -> Event:
        """Fetch one event."""
        return Event.from_dict(
            self._request("GET", f"/v1/events/{urllib.parse.quote(event_id, safe='')}")
        )

    def update(
        self,
        event_id: str,
        patch: JSON,
        *,
        version: Optional[int] = None,
    ) -> Event:
        """Patch an event; pass ``version`` for If-Match optimistic concurrency."""
        headers = {}
        if version is not None:
            headers["If-Match"] = f'"{version}"'
        data = self._request(
            "PATCH",
            f"/v1/events/{urllib.parse.quote(event_id, safe='')}",
            body=patch,
            headers=headers,
        )
        return Event.from_dict(data)

    def delete(self, event_id: str, *, version: Optional[int] = None) -> None:
        """Soft-delete an event. Deleting an already-deleted event is a no-op."""
        headers = {}
        if version is not None:
            headers["If-Match"] = f'"{version}"'
        self._request(
            "DELETE",
            f"/v1/events/{urllib.parse.quote(event_id, safe='')}",
            headers=headers,
        )

    def list_events(
        self,
        *,
        namespace: Optional[str] = None,
        event_type: Optional[str] = None,
        user_id: Optional[str] = None,
        start: Optional[datetime | str] = None,
        end: Optional[datetime | str] = None,
        limit: Optional[int] = None,
        offset: Optional[int] = None,
    ) -> ListResult:
        """Return a page of events, newest first."""
        params = self._params(
            namespace=namespace,
            event_type=event_type,
            user_id=user_id,
            start=start,
            end=end,
            limit=limit,
            offset=offset,
        )
        return ListResult.from_dict(self._request("GET", "/v1/events", query=params))

    def count(
        self,
        *,
        namespace: Optional[str] = None,
        event_type: Optional[str] = None,
        user_id: Optional[str] = None,
        start: Optional[datetime | str] = None,
        end: Optional[datetime | str] = None,
        group_by: str = "type",
        limit: Optional[int] = None,
    ) -> CountResult:
        """Grouped counts over the merged buffer + warehouse view."""
        params = self._params(
            namespace=namespace,
            event_type=event_type,
            user_id=user_id,
            start=start,
            end=end,
            limit=limit,
            group_by=group_by,
        )
        return CountResult.from_dict(
            self._request("GET", "/v1/analytics/count", query=params)
        )

    def flush(self) -> JSON:
        """Ask the server to drain the Redis dirty queue immediately."""
        return self._request("POST", "/v1/admin/flush") or {}

    def _params(
        self,
        *,
        namespace: Optional[str],
        event_type: Optional[str],
        user_id: Optional[str],
        start: Optional[datetime | str],
        end: Optional[datetime | str],
        limit: Optional[int],
        offset: Optional[int] = None,
        group_by: Optional[str] = None,
    ) -> List[tuple[str, str]]:
        params: List[tuple[str, str]] = []
        ns = namespace or self.namespace
        if ns:
            params.append(("namespace", ns))
        if event_type:
            params.append(("type", event_type))
        if user_id:
            params.append(("user_id", user_id))
        if start is not None:
            params.append(("from", format_time(start) or ""))
        if end is not None:
            params.append(("to", format_time(end) or ""))
        if limit is not None:
            params.append(("limit", str(limit)))
        if offset is not None:
            params.append(("offset", str(offset)))
        if group_by:
            params.append(("group_by", group_by))
        return params

    def _request(
        self,
        method: str,
        path: str,
        *,
        body: Optional[JSON] = None,
        query: Optional[List[tuple[str, str]]] = None,
        headers: Optional[Dict[str, str]] = None,
    ) -> Any:
        url = self.base_url + path
        if query:
            url += "?" + urllib.parse.urlencode(query)
        data = None
        request_headers = {
            "Accept": "application/json",
            "User-Agent": "rdatabase-python-sdk/0.1.0",
        }
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            request_headers["Content-Type"] = "application/json"
        if self.api_key:
            request_headers["X-API-Key"] = self.api_key
        if headers:
            request_headers.update(headers)
        req = urllib.request.Request(url, data=data, method=method, headers=request_headers)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read()
                if not raw:
                    return None
                return json.loads(raw)
        except urllib.error.HTTPError as exc:
            raw = exc.read()
            payload: JSON = {}
            try:
                payload = json.loads(raw) if raw else {}
            except ValueError:
                payload = {}
            error = payload.get("error") or {}
            raise RDatabaseError(
                exc.code,
                error.get("code", "http_error"),
                error.get("message") or raw.decode("utf-8", "replace") or exc.reason,
                error.get("field"),
                payload.get("request_id"),
            ) from exc
        except (urllib.error.URLError, socket.timeout, TimeoutError) as exc:
            reason = getattr(exc, "reason", exc)
            raise RDatabaseError(0, "network_error", f"network error: {reason}") from exc

    def __enter__(self) -> "Client":
        return self

    def __exit__(self, *args: object) -> None:
        return None
