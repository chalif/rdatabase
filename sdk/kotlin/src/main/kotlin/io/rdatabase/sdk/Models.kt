package io.rdatabase.sdk

import okhttp3.OkHttpClient

/** Configuration for [RDatabaseClient]. */
data class RDatabaseConfig @JvmOverloads constructor(
    val baseUrl: String = "http://localhost:8080",
    val apiKey: String? = null,
    val namespace: String? = null,
    val connectTimeoutMs: Long = 5_000,
    val readTimeoutMs: Long = 15_000,
    /** Optional shared OkHttp client (connection pooling, interceptors, etc.). */
    val httpClient: OkHttpClient? = null,
)

/** A stored event. Timestamps are RFC3339 strings to stay Android-API friendly. */
data class Event(
    val id: String,
    val namespace: String,
    val type: String,
    val userId: String,
    val timestamp: String,
    val properties: Map<String, Any?>,
    val version: Long,
    val deleted: Boolean,
    val receivedAt: String?,
    val updatedAt: String?,
)

/** Input for [RDatabaseClient.capture] / [RDatabaseClient.captureBatch]. */
data class EventInput @JvmOverloads constructor(
    val type: String,
    val userId: String? = null,
    val properties: Map<String, Any?>? = null,
    val id: String? = null,
    val namespace: String? = null,
    val timestamp: String? = null,
)

/** Partial update. Null fields are left unchanged by the server. */
data class Patch @JvmOverloads constructor(
    val type: String? = null,
    val namespace: String? = null,
    val userId: String? = null,
    val timestamp: String? = null,
    val properties: Map<String, Any?>? = null,
) {
    fun isEmpty(): Boolean =
        type == null && namespace == null && userId == null &&
            timestamp == null && properties == null
}

/** Filters for [RDatabaseClient.list]. */
data class ListParams @JvmOverloads constructor(
    val namespace: String? = null,
    val type: String? = null,
    val userId: String? = null,
    val from: String? = null,
    val to: String? = null,
    val limit: Int? = null,
    val offset: Int? = null,
)

data class ListResult(
    val events: List<Event>,
    val limit: Int,
    val offset: Int,
)

/** Filters for [RDatabaseClient.count]. */
data class CountParams @JvmOverloads constructor(
    val namespace: String? = null,
    val type: String? = null,
    val userId: String? = null,
    val from: String? = null,
    val to: String? = null,
    val groupBy: String = "type",
    val limit: Int? = null,
)

data class GroupCount(val key: String, val count: Long)

data class CountResult(
    val groupBy: String,
    val from: String,
    val to: String,
    val total: Long,
    val rows: List<GroupCount>,
    val pendingDirty: Int,
)

/** A non-2xx response (status > 0) or a transport failure (status == 0). */
class RDatabaseException(
    val status: Int,
    val code: String,
    message: String,
    val field: String? = null,
    val requestId: String? = null,
) : RuntimeException(message)
