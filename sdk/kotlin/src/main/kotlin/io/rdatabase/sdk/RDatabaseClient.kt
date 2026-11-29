package io.rdatabase.sdk

import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONArray
import org.json.JSONObject
import java.io.Closeable
import java.io.IOException
import java.net.URLEncoder
import java.util.concurrent.TimeUnit

/**
 * Official Kotlin/Android client for rdatabase. Methods are synchronous; call
 * them from a background thread/coroutine on Android.
 *
 * ```kotlin
 * val client = RDatabaseClient(RDatabaseConfig(
 *     baseUrl = "http://10.0.2.2:8080",
 *     apiKey = "dev-key",
 * ))
 * val event = client.capture(EventInput(type = "signup", userId = "u1"))
 * ```
 */
class RDatabaseClient(config: RDatabaseConfig) : Closeable {
    private val baseUrl = config.baseUrl.trimEnd('/')
    private val apiKey = config.apiKey
    private val namespace = config.namespace?.takeIf { it.isNotBlank() }
    private val ownedClient = config.httpClient == null
    private val http: OkHttpClient = config.httpClient ?: OkHttpClient.Builder()
        .connectTimeout(config.connectTimeoutMs, TimeUnit.MILLISECONDS)
        .readTimeout(config.readTimeoutMs, TimeUnit.MILLISECONDS)
        .build()
    private val jsonMedia = "application/json; charset=utf-8".toMediaType()

    init {
        require(baseUrl.startsWith("http://") || baseUrl.startsWith("https://")) {
            "invalid baseUrl: ${config.baseUrl}"
        }
    }

    /** Java-friendly convenience constructor. */
    @JvmOverloads
    constructor(
        baseUrl: String,
        apiKey: String? = null,
        namespace: String? = null,
    ) : this(RDatabaseConfig(baseUrl = baseUrl, apiKey = apiKey, namespace = namespace))

    fun capture(input: EventInput): Event {
        val response = request("POST", "/v1/events", body = eventPayload(input))
        return parseEvent(response ?: error("empty response"))
    }

    fun captureBatch(events: List<EventInput>): List<Event> {
        val array = JSONArray()
        events.forEach { array.put(eventPayload(it)) }
        val response = request("POST", "/v1/events/batch", body = JSONObject().put("events", array))
        val result = response?.optJSONArray("events") ?: JSONArray()
        return (0 until result.length()).map { parseEvent(result.getJSONObject(it)) }
    }

    fun get(id: String): Event {
        val response = request("GET", "/v1/events/${escape(id)}")
        return parseEvent(response ?: error("empty response"))
    }

    fun update(id: String, patch: Patch, version: Long? = null): Event {
        require(!patch.isEmpty()) { "patch must contain at least one field" }
        val headers = buildMap {
            if (version != null) put("If-Match", "\"$version\"")
        }
        val response = request(
            "PATCH",
            "/v1/events/${escape(id)}",
            body = patchPayload(patch),
            headers = headers,
        )
        return parseEvent(response ?: error("empty response"))
    }

    fun delete(id: String, version: Long? = null) {
        val headers = buildMap {
            if (version != null) put("If-Match", "\"$version\"")
        }
        request("DELETE", "/v1/events/${escape(id)}", headers = headers)
    }

    fun list(params: ListParams = ListParams()): ListResult {
        val query = linkedMapOf<String, String>()
        (params.namespace ?: namespace)?.let { query["namespace"] = it }
        params.type?.let { query["type"] = it }
        params.userId?.let { query["user_id"] = it }
        params.from?.let { query["from"] = it }
        params.to?.let { query["to"] = it }
        params.limit?.let { query["limit"] = it.toString() }
        params.offset?.let { query["offset"] = it.toString() }
        val response = request("GET", "/v1/events", query = query) ?: return ListResult(emptyList(), 0, 0)
        val eventsJson = response.optJSONArray("events") ?: JSONArray()
        val events = (0 until eventsJson.length()).map { parseEvent(eventsJson.getJSONObject(it)) }
        return ListResult(events, response.optInt("limit", 0), response.optInt("offset", 0))
    }

    fun count(params: CountParams = CountParams()): CountResult {
        val query = linkedMapOf<String, String>()
        (params.namespace ?: namespace)?.let { query["namespace"] = it }
        params.type?.let { query["type"] = it }
        params.userId?.let { query["user_id"] = it }
        params.from?.let { query["from"] = it }
        params.to?.let { query["to"] = it }
        query["group_by"] = params.groupBy
        params.limit?.let { query["limit"] = it.toString() }
        val response = request("GET", "/v1/analytics/count", query = query)
            ?: error("empty response")
        val rowsJson = response.optJSONArray("rows") ?: JSONArray()
        val rows = (0 until rowsJson.length()).map {
            val row = rowsJson.getJSONObject(it)
            GroupCount(row.optString("key"), row.optLong("count"))
        }
        return CountResult(
            groupBy = response.optString("group_by", params.groupBy),
            from = response.optString("from"),
            to = response.optString("to"),
            total = response.optLong("total"),
            rows = rows,
            pendingDirty = response.optInt("pending_dirty", 0),
        )
    }

    fun flush() {
        request("POST", "/v1/admin/flush", body = JSONObject())
    }

    override fun close() {
        if (ownedClient) {
            http.connectionPool.evictAll()
            http.dispatcher.executorService.shutdown()
        }
    }

    private fun request(
        method: String,
        path: String,
        query: Map<String, String> = emptyMap(),
        body: JSONObject? = null,
        headers: Map<String, String> = emptyMap(),
    ): JSONObject? {
        val urlBuilder = (baseUrl + path).toHttpUrl().newBuilder()
        query.forEach { (key, value) -> urlBuilder.addQueryParameter(key, value) }
        val payload: RequestBody? = when {
            body != null -> body.toString().toRequestBody(jsonMedia)
            method == "POST" || method == "PATCH" -> JSONObject().toString().toRequestBody(jsonMedia)
            else -> null
        }
        val builder = Request.Builder()
            .url(urlBuilder.build())
            .header("Accept", "application/json")
            .header("User-Agent", "rdatabase-kotlin-sdk/0.1.0")
        apiKey?.let { builder.header("X-API-Key", it) }
        headers.forEach { (key, value) -> builder.header(key, value) }
        builder.method(method, payload)

        val response = try {
            http.newCall(builder.build()).execute()
        } catch (e: IOException) {
            throw RDatabaseException(0, "network_error", "Network error: ${e.message}")
        }
        response.use {
            val text = it.body?.string().orEmpty()
            if (!it.isSuccessful) {
                throw parseError(it.code, text)
            }
            if (it.code == 204 || text.isBlank()) return null
            return try {
                JSONObject(text)
            } catch (e: Exception) {
                throw RDatabaseException(it.code, "decode_error", "Response is not valid JSON")
            }
        }
    }

    private fun parseError(status: Int, text: String): RDatabaseException {
        val objectValue = runCatching { JSONObject(text) }.getOrNull()
        val error = objectValue?.optJSONObject("error")
        val message = error?.optString("message").orEmpty().ifBlank {
            text.ifBlank { "HTTP $status" }
        }
        return RDatabaseException(
            status = status,
            code = error?.optString("code").orEmpty().ifBlank { "http_error" },
            message = message,
            field = error?.optString("field")?.takeIf { it.isNotBlank() },
            requestId = objectValue?.optString("request_id")?.takeIf { it.isNotBlank() },
        )
    }

    private fun eventPayload(input: EventInput): JSONObject {
        val payload = JSONObject().put("type", input.type)
        val ns = input.namespace ?: namespace
        if (!ns.isNullOrBlank()) payload.put("namespace", ns)
        input.id?.let { payload.put("id", it) }
        input.userId?.let { payload.put("user_id", it) }
        input.timestamp?.let { payload.put("timestamp", it) }
        input.properties?.let { payload.put("properties", toJson(it)) }
        return payload
    }

    private fun patchPayload(patch: Patch): JSONObject {
        val payload = JSONObject()
        patch.type?.let { payload.put("type", it) }
        patch.namespace?.let { payload.put("namespace", it) }
        patch.userId?.let { payload.put("user_id", it) }
        patch.timestamp?.let { payload.put("timestamp", it) }
        patch.properties?.let { payload.put("properties", toJson(it)) }
        return payload
    }

    private fun parseEvent(value: JSONObject): Event {
        val props = value.optJSONObject("properties")?.asKotlinMap() ?: emptyMap()
        return Event(
            id = value.getString("id"),
            namespace = value.optString("namespace"),
            type = value.optString("type"),
            userId = value.optString("user_id"),
            timestamp = value.optString("timestamp"),
            properties = props,
            version = value.optLong("version", 1),
            deleted = value.optBoolean("deleted", false),
            receivedAt = value.optString("received_at").takeIf { it.isNotBlank() },
            updatedAt = value.optString("updated_at").takeIf { it.isNotBlank() },
        )
    }

    private fun escape(value: String): String = URLEncoder.encode(value, "UTF-8")

    private fun toJson(value: Any?): Any = when (value) {
        null -> JSONObject.NULL
        is Map<*, *> -> JSONObject().also { obj ->
            value.forEach { (k, v) -> obj.put(k.toString(), toJson(v)) }
        }
        is Iterable<*> -> JSONArray().also { array -> value.forEach { array.put(toJson(it)) } }
        is Array<*> -> JSONArray().also { array -> value.forEach { array.put(toJson(it)) } }
        else -> value
    }

    private fun JSONObject.asKotlinMap(): Map<String, Any?> {
        val result = linkedMapOf<String, Any?>()
        val keys = keys()
        while (keys.hasNext()) {
            val key = keys.next()
            result[key] = fromJsonValue(opt(key))
        }
        return result
    }

    private fun fromJsonValue(value: Any?): Any? = when (value) {
        null, JSONObject.NULL -> null
        is JSONObject -> value.asKotlinMap()
        is JSONArray -> (0 until value.length()).map { fromJsonValue(value.opt(it)) }
        else -> value
    }
}
