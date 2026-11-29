from __future__ import annotations

import json
import threading
import unittest
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Dict, List
from urllib.parse import urlparse

from rdatabase import Client, RDatabaseError


class Handler(BaseHTTPRequestHandler):
    server: "TestServer"

    def log_message(self, *args: object) -> None:  # silence test output
        pass

    def _send(self, status: int, payload: Dict[str, Any] | None = None) -> None:
        raw = b"" if payload is None else json.dumps(payload).encode()
        self.send_response(status)
        if payload is not None:
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def _body(self) -> Dict[str, Any]:
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length) if length else b""
        return json.loads(raw) if raw else {}

    def _handle(self, method: str) -> None:
        self.server.requests.append(
            {
                "method": method,
                "path": self.path,
                "headers": dict(self.headers),
                "body": self._body() if method in {"POST", "PATCH"} else {},
            }
        )
        parsed = urlparse(self.path)
        if parsed.path.endswith("/missing"):
            self._send(
                404,
                {
                    "error": {"code": "not_found", "message": "event not found"},
                    "request_id": "r1",
                },
            )
            return
        if parsed.path == "/v1/events" and method == "POST":
            self._send(201, {"id":"e1","namespace":"tenant","type":"signup","timestamp":"2026-11-29T12:00:00Z","properties":{},"version":1,"received_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"})
            return
        if parsed.path == "/v1/events/batch":
            self._send(201, {"events": [{"id":"a","namespace":"tenant","type":"a","timestamp":"2026-11-29T12:00:00Z","properties":{},"version":1,"received_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"}, {"id":"b","namespace":"tenant","type":"b","timestamp":"2026-11-29T12:00:00Z","properties":{},"version":1,"received_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"}]})
            return
        if parsed.path == "/v1/analytics/count":
            self._send(
                200,
                {
                    "group_by": "type",
                    "from": "2026-11-01T00:00:00Z",
                    "to": "2026-11-30T00:00:00Z",
                    "total": 2,
                    "rows": [{"key": "signup", "count": 2}],
                },
            )
            return
        if parsed.path == "/v1/events" and method == "GET":
            self._send(200, {"events": [{"id":"e1","namespace":"tenant","type":"signup","timestamp":"2026-11-29T12:00:00Z","properties":{},"version":1,"received_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"}], "limit": 10, "offset": 0})
            return
        if parsed.path.startswith("/v1/events/"):
            if method == "DELETE":
                self._send(204)
            else:
                self._send(200, {"id":"e1","namespace":"tenant","type":"purchase","timestamp":"2026-11-29T12:00:00Z","properties":{},"version":4,"received_at":"2026-11-29T12:00:00Z","updated_at":"2026-11-29T12:00:00Z"})
            return
        self._send(200, {"status": "ok"})

    def do_GET(self) -> None:
        self._handle("GET")

    def do_POST(self) -> None:
        self._handle("POST")

    def do_PATCH(self) -> None:
        self._handle("PATCH")

    def do_DELETE(self) -> None:
        self._handle("DELETE")


class TestServer(ThreadingHTTPServer):
    requests: List[Dict[str, Any]]


class ClientTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.server = TestServer(("127.0.0.1", 0), Handler)
        cls.server.requests = []
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base_url = f"http://127.0.0.1:{cls.server.server_address[1]}"

    @classmethod
    def tearDownClass(cls) -> None:
        cls.server.shutdown()
        cls.server.server_close()
        cls.thread.join(timeout=2)

    def setUp(self) -> None:
        self.server.requests.clear()
        self.client = Client(self.base_url, api_key="secret", namespace="tenant")

    def test_capture(self) -> None:
        event = self.client.capture(
            "signup", user_id="u1", properties={"plan": "pro"}, timestamp=datetime(2026, 11, 29, tzinfo=timezone.utc)
        )
        self.assertEqual(event.id, "e1")
        req = self.server.requests[0]
        self.assertEqual({k.lower(): v for k, v in req["headers"].items()}.get("x-api-key"), "secret")
        self.assertEqual(req["body"]["namespace"], "tenant")
        self.assertEqual(req["body"]["user_id"], "u1")
        self.assertTrue(req["body"]["timestamp"].endswith("Z"))

    def test_update_and_error(self) -> None:
        event = self.client.update("e1", {"type": "purchase"}, version=3)
        self.assertEqual(event.version, 4)
        self.assertEqual(
            {k.lower(): v for k, v in self.server.requests[0]["headers"].items()}.get("if-match"),
            '"3"',
        )
        with self.assertRaises(RDatabaseError) as ctx:
            self.client.get("missing")
        self.assertEqual(ctx.exception.status, 404)
        self.assertEqual(ctx.exception.code, "not_found")
        self.assertEqual(ctx.exception.request_id, "r1")

    def test_list_and_count(self) -> None:
        result = self.client.list_events(
            event_type="signup", start=datetime(2026, 11, 1, tzinfo=timezone.utc), limit=10
        )
        self.assertEqual(result.limit, 10)
        path = self.server.requests[0]["path"]
        self.assertIn("namespace=tenant", path)
        self.assertIn("type=signup", path)
        self.assertIn("limit=10", path)
        count = self.client.count(group_by="type")
        self.assertEqual(count.total, 2)
        self.assertEqual(count.rows[0].key, "signup")

    def test_batch_delete_flush(self) -> None:
        events = self.client.capture_batch(
            [{"type": "a"}, {"type": "b", "user_id": "u2"}]
        )
        self.assertEqual(len(events), 2)
        self.assertEqual(events[0].id, "a")
        self.client.delete("e1", version=1)
        self.client.flush()
        self.assertEqual(
            [r["method"] for r in self.server.requests],
            ["POST", "DELETE", "POST"],
        )


if __name__ == "__main__":
    unittest.main()
