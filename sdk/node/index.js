/**
 * Official Node.js client for the rdatabase HTTP API.
 *
 * Requires Node 18+ (global fetch). Zero runtime dependencies.
 */

export class RDatabaseError extends Error {
  constructor(status, code, message, field, requestId) {
    super(message || `rdatabase request failed with HTTP ${status}`);
    this.name = "RDatabaseError";
    this.status = status;
    this.code = code || "http_error";
    this.field = field || undefined;
    this.requestId = requestId || undefined;
  }
}

export class RDatabaseClient {
  /**
   * @param {object} [config]
   * @param {string} [config.baseUrl]
   * @param {string} [config.apiKey]
   * @param {string} [config.namespace]
   * @param {number} [config.timeoutMs]
   * @param {typeof fetch} [config.fetch]
   */
  constructor(config = {}) {
    this.baseUrl = String(config.baseUrl || "http://localhost:8080").replace(/\/+$/, "");
    this.apiKey = config.apiKey || "";
    this.namespace = config.namespace || "";
    this.timeoutMs = config.timeoutMs ?? 15000;
    this.fetchImpl = config.fetch || globalThis.fetch;
    if (typeof this.fetchImpl !== "function") {
      throw new Error("rdatabase: fetch is not available; use Node 18+ or pass config.fetch");
    }
    if (!/^https?:\/\//.test(this.baseUrl)) {
      throw new Error(`rdatabase: invalid baseUrl ${this.baseUrl}`);
    }
  }

  /** Create one event. */
  async capture(input) {
    return this.#request("POST", "/v1/events", { body: this.#eventPayload(input) });
  }

  /** Atomically create a batch of events. */
  async captureBatch(events) {
    if (!Array.isArray(events)) throw new TypeError("rdatabase: events must be an array");
    return this.#request("POST", "/v1/events/batch", {
      body: { events: events.map((e) => this.#eventPayload(e)) },
    });
  }

  /** Fetch one event. */
  async get(id) {
    return this.#request("GET", `/v1/events/${encodeURIComponent(id)}`);
  }

  /**
   * Patch an event. Pass version to send If-Match and get a 412 on conflict.
   */
  async update(id, patch, version) {
    const headers = {};
    if (version !== undefined && version !== null) headers["If-Match"] = `"${version}"`;
    return this.#request("PATCH", `/v1/events/${encodeURIComponent(id)}`, {
      body: normalizePatch(patch),
      headers,
    });
  }

  /** Soft-delete an event. */
  async delete(id, version) {
    const headers = {};
    if (version !== undefined && version !== null) headers["If-Match"] = `"${version}"`;
    await this.#request("DELETE", `/v1/events/${encodeURIComponent(id)}`, { headers });
  }

  /**
   * List events.
   * @param {object} [params]
   * @param {string} [params.namespace]
   * @param {string} [params.type]
   * @param {string} [params.userId]
   * @param {Date|string} [params.from]
   * @param {Date|string} [params.to]
   * @param {number} [params.limit]
   * @param {number} [params.offset]
   */
  async list(params = {}) {
    return this.#request("GET", "/v1/events", { query: this.#query(params) });
  }

  /**
   * Grouped analytics counts.
   * @param {object} [params]
   * @param {string} [params.namespace]
   * @param {string} [params.groupBy]
   * @param {number} [params.limit]
   */
  async count(params = {}) {
    return this.#request("GET", "/v1/analytics/count", { query: this.#query(params, true) });
  }

  /** Force a flush of buffered events into ClickHouse. */
  async flush() {
    return this.#request("POST", "/v1/admin/flush");
  }

  #eventPayload(input) {
    const copy = { ...input };
    if (copy.userId !== undefined && copy.user_id === undefined) {
      copy.user_id = copy.userId;
      delete copy.userId;
    }
    if (!copy.namespace && this.namespace) copy.namespace = this.namespace;
    return copy;
  }

  #query(params, count = false) {
    const q = new URLSearchParams();
    const ns = params.namespace || this.namespace;
    if (ns) q.set("namespace", ns);
    if (params.type) q.set("type", params.type);
    if (params.userId) q.set("user_id", params.userId);
    if (params.from) q.set("from", toISO(params.from));
    if (params.to) q.set("to", toISO(params.to));
    if (params.limit !== undefined && params.limit !== null) q.set("limit", String(params.limit));
    if (params.offset !== undefined && params.offset !== null) q.set("offset", String(params.offset));
    if (count && params.groupBy) q.set("group_by", params.groupBy);
    return q;
  }

  async #request(method, path, { body, query, headers = {} } = {}) {
    const url = new URL(this.baseUrl + path);
    if (query) {
      for (const [k, v] of query) url.searchParams.append(k, v);
    }
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    const init = {
      method,
      headers: {
        Accept: "application/json",
        "User-Agent": "rdatabase-node-sdk/0.1.0",
        ...headers,
      },
      signal: controller.signal,
    };
    if (this.apiKey) init.headers["X-API-Key"] = this.apiKey;
    if (body !== undefined) {
      init.headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }

    let response;
    try {
      response = await this.fetchImpl(url, init);
    } catch (cause) {
      if (cause?.name === "AbortError") {
        throw new RDatabaseError(0, "timeout", `request timed out after ${this.timeoutMs}ms`);
      }
      throw new RDatabaseError(0, "network_error", `network error: ${cause?.message || cause}`);
    } finally {
      clearTimeout(timer);
    }

    const text = await response.text();
    let payload;
    if (text) {
      try {
        payload = JSON.parse(text);
      } catch {
        payload = undefined;
      }
    }
    if (!response.ok) {
      const err = payload?.error || {};
      throw new RDatabaseError(
        response.status,
        err.code,
        err.message || text || response.statusText,
        err.field,
        payload?.request_id
      );
    }
    if (response.status === 204 || !text) return null;
    return payload;
  }
}

function normalizePatch(patch) {
  const copy = { ...patch };
  if (copy.userId !== undefined && copy.user_id === undefined) {
    copy.user_id = copy.userId;
    delete copy.userId;
  }
  return copy;
}

function toISO(value) {
  if (value instanceof Date) return value.toISOString();
  return String(value);
}

export default RDatabaseClient;
