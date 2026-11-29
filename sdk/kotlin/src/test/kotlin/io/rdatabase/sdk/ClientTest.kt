package io.rdatabase.sdk

import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertNotNull

class ClientTest {
    private fun clientWith(server: MockWebServer): RDatabaseClient =
        RDatabaseClient(
            RDatabaseConfig(
                baseUrl = server.url("/").toString(),
                apiKey = "secret",
                namespace = "tenant",
            ),
        )

    private fun eventJson(id: String = "e1", version: Long = 1, eventType: String = "signup"): String =
        """
        {"id":"$id","namespace":"tenant","type":"$eventType","user_id":"u1",
         "timestamp":"2026-11-29T12:00:00Z","properties":{"plan":"pro"},
         "version":$version,"received_at":"2026-11-29T12:00:00Z",
         "updated_at":"2026-11-29T12:00:00Z"}
        """.trimIndent()

    @Test
    fun captureSendsAuthAndNamespace() {
        val server = MockWebServer()
        server.start()
        try {
            server.enqueue(MockResponse().setResponseCode(201).setBody(eventJson()))
            val client = clientWith(server)
            val event = client.capture(EventInput(type = "signup", userId = "u1", properties = mapOf("plan" to "pro")))
            assertEquals("e1", event.id)
            assertEquals("pro", event.properties["plan"])
            val request = server.takeRequest()
            assertEquals("secret", request.getHeader("X-API-Key"))
            val body = request.body.readUtf8()
            assertNotNull(body.takeIf { it.contains("\"namespace\":\"tenant\"") })
            assertNotNull(body.takeIf { it.contains("\"user_id\":\"u1\"") })
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun updateSendsIfMatchAndSurfacesApiErrors() {
        val server = MockWebServer()
        server.start()
        try {
            server.enqueue(MockResponse().setResponseCode(200).setBody(eventJson(version = 4, eventType = "purchase")))
            server.enqueue(
                MockResponse().setResponseCode(404).setBody(
                    """{"error":{"code":"not_found","message":"event not found"},"request_id":"r1"}""",
                ),
            )
            val client = clientWith(server)
            val event = client.update("e1", Patch(type = "purchase"), version = 3)
            assertEquals(4, event.version)
            assertEquals("\"3\"", server.takeRequest().getHeader("If-Match"))

            val error = assertFailsWith<RDatabaseException> { client.get("missing") }
            assertEquals(404, error.status)
            assertEquals("not_found", error.code)
            assertEquals("r1", error.requestId)
        } finally {
            server.shutdown()
        }
    }

    @Test
    fun batchListAndCount() {
        val server = MockWebServer()
        server.start()
        try {
            server.enqueue(
                MockResponse().setResponseCode(201).setBody("""{"events":[${eventJson("a")},${eventJson("b")}]}"""),
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """{"events":[${eventJson()}],"limit":10,"offset":0}""",
                ),
            )
            server.enqueue(
                MockResponse().setResponseCode(200).setBody(
                    """{"group_by":"type","from":"2026-11-01T00:00:00Z","to":"2026-11-30T00:00:00Z",
                       "total":2,"rows":[{"key":"signup","count":2}]}""",
                ),
            )
            val client = clientWith(server)
            val batch = client.captureBatch(listOf(EventInput("a"), EventInput("b")))
            assertEquals(2, batch.size)
            server.takeRequest()

            val list = client.list(ListParams(type = "signup", limit = 10))
            assertEquals(1, list.events.size)
            assertEquals("/v1/events?namespace=tenant&type=signup&limit=10", server.takeRequest().path)

            val count = client.count(CountParams(groupBy = "type"))
            assertEquals(2L, count.total)
            assertEquals("signup", count.rows.first().key)
        } finally {
            server.shutdown()
        }
    }
}
