import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { RDatabaseClient, RDatabaseError } from "../index.js";

async function withServer(t, handler) {
  const server = http.createServer(handler);
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  t.after(() => new Promise((resolve) => server.close(resolve)));
  return `http://127.0.0.1:${port}`;
}

async function readJSON(req) {
  let raw = "";
  for await (const chunk of req) raw += chunk;
  return raw ? JSON.parse(raw) : undefined;
}

test("capture sends auth, namespace and properties", async (t) => {
  let seen;
  const baseUrl = await withServer(t, async (req, res) => {
    seen = { url: req.url, key: req.headers["x-api-key"], body: await readJSON(req) };
    res.writeHead(201, { "content-type": "application/json" });
    res.end(JSON.stringify({ id: "e1", namespace: "tenant", type: "signup", version: 1 }));
  });
  const client = new RDatabaseClient({ baseUrl, apiKey: "secret", namespace: "tenant" });
  const event = await client.capture({ type: "signup", userId: "u1", properties: { plan: "pro" } });
  assert.equal(event.id, "e1");
  assert.equal(seen.key, "secret");
  assert.equal(seen.body.namespace, "tenant");
  assert.equal(seen.body.user_id, "u1");
});

test("update sends If-Match and parses API errors", async (t) => {
  const baseUrl = await withServer(t, async (req, res) => {
    if (req.url.includes("missing")) {
      res.writeHead(404, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: { code: "not_found", message: "event not found" }, request_id: "r1" }));
      return;
    }
    assert.equal(req.headers["if-match"], '"3"');
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ id: "e1", version: 4, type: "purchase" }));
  });
  const client = new RDatabaseClient({ baseUrl });
  const event = await client.update("e1", { type: "purchase" }, 3);
  assert.equal(event.version, 4);
  await assert.rejects(
    () => client.get("missing"),
    (err) => {
      assert.ok(err instanceof RDatabaseError);
      assert.equal(err.status, 404);
      assert.equal(err.code, "not_found");
      assert.equal(err.requestId, "r1");
      return true;
    }
  );
});

test("list and count build the expected query", async (t) => {
  let query = "";
  const baseUrl = await withServer(t, async (req, res) => {
    query = req.url;
    if (req.url.startsWith("/v1/analytics")) {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ group_by: "type", total: 2, rows: [{ key: "signup", count: 2 }] }));
      return;
    }
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ events: [], limit: 10, offset: 0 }));
  });
  const client = new RDatabaseClient({ baseUrl, namespace: "tenant" });
  await client.list({ type: "signup", from: new Date("2026-11-01T00:00:00Z"), limit: 10 });
  assert.match(query, /namespace=tenant/);
  assert.match(query, /type=signup/);
  assert.match(query, /limit=10/);
  const count = await client.count({ groupBy: "type" });
  assert.equal(count.total, 2);
  assert.match(query, /group_by=type/);
});

test("batch, delete and flush", async (t) => {
  const paths = [];
  const baseUrl = await withServer(t, async (req, res) => {
    paths.push(`${req.method} ${req.url}`);
    await readJSON(req);
    if (req.url === "/v1/events/batch") {
      res.writeHead(201, { "content-type": "application/json" });
      res.end(JSON.stringify({ events: [{ id: "a" }, { id: "b" }] }));
      return;
    }
    if (req.url === "/v1/events/a") {
      res.writeHead(204);
      res.end();
      return;
    }
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ status: "ok" }));
  });
  const client = new RDatabaseClient({ baseUrl });
  const batch = await client.captureBatch([{ type: "a" }, { type: "b" }]);
  assert.equal(batch.events.length, 2);
  await client.delete("a", 1);
  await client.flush();
  assert.deepEqual(paths, ["POST /v1/events/batch", "DELETE /v1/events/a", "POST /v1/admin/flush"]);
});
