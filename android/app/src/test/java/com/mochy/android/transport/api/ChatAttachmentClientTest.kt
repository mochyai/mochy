package com.mochy.android.transport.api

import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.transport.http.HTTPClient
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class ChatAttachmentClientTest {
    private lateinit var server: MockWebServer

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun uploadAttachmentPresignsPutsAndCommitsThenResolvesDownloadUrl() = runBlocking {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val uploadTarget = "$baseUrl/storage/put/obj_123"
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"upload_url":"$uploadTarget","object_id":"obj_123","s3_key":"u/o1/obj_123.png","headers":{"X-Upload":"1"}}""",
            ),
        )
        server.enqueue(MockResponse().setResponseCode(200))
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"object_id":"obj_123","s3_key":"u/o1/obj_123.png","name":"photo.png","mime":"image/png","size":4}""",
            ),
        )
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"url":"https://cdn.example/signed/obj_123.png","expires_in":300}""",
            ),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "tok-1" },
        )
        val client = ChatAttachmentClient(httpClient)
        val uploaded = client.uploadAttachment(
            fileName = "photo.png",
            mimeType = "image/png",
            bytes = byteArrayOf(1, 2, 3, 4),
            idemKey = "idem-1",
        )

        assertEquals("obj_123", uploaded.objectId)
        assertEquals("u/o1/obj_123.png", uploaded.s3Key)
        assertEquals("photo.png", uploaded.name)
        assertEquals(4L, uploaded.sizeBytes)

        val downloadUrl = client.resolveDownloadUrl("u/o1/obj_123.png")
        assertEquals("https://cdn.example/signed/obj_123.png", downloadUrl)

        val r1 = server.takeRequest()
        assertEquals("/api/files/presign-upload", r1.path)
        assertEquals("Bearer tok-1", r1.getHeader("Authorization"))
        val r2 = server.takeRequest()
        assertEquals("/storage/put/obj_123", r2.path)
        assertEquals("PUT", r2.method)
        assertEquals("1", r2.getHeader("X-Upload"))
        val r3 = server.takeRequest()
        assertEquals("/api/files/commit", r3.path)
        val r4 = server.takeRequest()
        assertTrue(r4.path!!.startsWith("/api/files/download-url?s3_key="))
    }

    @Test
    fun outboundMessageWireUsesNativeTDiscriminatorAndTextOnlyUsesContent() {
        val textOnly = buildOutboundMessageWire(
            content = "hello",
            parts = listOf(MessagePart.Text("hello")),
        )
        assertEquals("hello", textOnly.content)
        assertNull(textOnly.parts)

        val multimodal = buildOutboundMessageWire(
            content = "describe",
            parts = listOf(
                MessagePart.Text("describe"),
                MessagePart.ImageAttachment(id = "obj_1", ref = "u/o1/a.png", mimeType = "image/png"),
                MessagePart.FileReference(id = "obj_2", name = "spec.pdf", path = "u/o1/spec.pdf", mimeType = "application/pdf", sizeBytes = 512L),
            ),
        )
        assertNull(multimodal.content)
        val parts = multimodal.parts!!
        assertEquals(3, parts.size)
        assertEquals("text", parts[0].jsonObject["t"]?.jsonPrimitive?.content)
        assertEquals("image", parts[1].jsonObject["t"]?.jsonPrimitive?.content)
        assertEquals("u/o1/a.png", parts[1].jsonObject["key"]?.jsonPrimitive?.content)
        assertEquals("file", parts[2].jsonObject["t"]?.jsonPrimitive?.content)
        assertEquals("u/o1/spec.pdf", parts[2].jsonObject["key"]?.jsonPrimitive?.content)

        // Verify inbound native "t" parts parse cleanly.
        val inboundJson = Json.parseToJsonElement(
            """
            {
              "branch_id": "b1",
              "tree_id": "t1",
              "messages": [
                {
                  "no": 1,
                  "node": {
                    "id": "n1",
                    "role": "user",
                    "parts": [
                      {"t": "text", "text": "hi"},
                      {"t": "image", "key": "u/o1/a.png", "mime": "image/png"}
                    ]
                  }
                }
              ]
            }
            """.trimIndent(),
        ) as JsonObject
        val window = parseBranchMessagesWindow(inboundJson, defaultBranchId = "b1")
        assertEquals(1, window.messages.size)
        assertEquals("hi", window.messages.first().plainText)
        assertEquals(1, window.messages.first().parts.filterIsInstance<MessagePart.ImageAttachment>().size)
    }

    @Test
    fun uploadAttachmentPinsAuthSnapshotAcrossPresignPutAndCommit() = runBlocking {
        val baseUrl = server.url("/").toString().trimEnd('/')
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"upload_url":"/storage/put/rel_1","object_id":"obj_rel","s3_key":"u/a/rel_1.txt"}""",
            ),
        )
        server.enqueue(MockResponse().setResponseCode(200))
        server.enqueue(
            MockResponse().setResponseCode(200).setBody(
                """{"object_id":"obj_rel","s3_key":"u/a/rel_1.txt","name":"note.txt","mime":"text/plain","size":3}""",
            ),
        )
        val pinnedA = com.mochy.android.transport.http.AuthSnapshot(
            serverUrl = baseUrl,
            scope = com.mochy.android.domain.ServerIdentityScope("srv-a", "user-a"),
            token = "tok-account-a",
            epoch = 1L,
        )
        val httpClient = HTTPClient(
            baseUrlProvider = { error("must use pinned AuthSnapshot") },
            bearerTokenProvider = { error("must use pinned AuthSnapshot") },
            authSnapshotProvider = {
                com.mochy.android.transport.http.AuthSnapshot(
                    serverUrl = "https://account-b.invalid",
                    scope = com.mochy.android.domain.ServerIdentityScope("srv-b", "user-b"),
                    token = "tok-account-b",
                    epoch = 2L,
                )
            },
        )
        val client = ChatAttachmentClient(httpClient)
        val uploaded = client.uploadAttachment(
            fileName = "note.txt",
            mimeType = "text/plain",
            bytes = byteArrayOf(1, 2, 3),
            idemKey = "idem-pin",
            authSnapshot = pinnedA,
        )
        assertEquals("obj_rel", uploaded.objectId)
        val presignReq = server.takeRequest()
        val putReq = server.takeRequest()
        val commitReq = server.takeRequest()
        assertEquals("/api/files/presign-upload", presignReq.path)
        assertEquals("Bearer tok-account-a", presignReq.getHeader("Authorization"))
        assertEquals("/storage/put/rel_1", putReq.path)
        assertEquals("Bearer tok-account-a", putReq.getHeader("Authorization"))
        assertEquals("/api/files/commit", commitReq.path)
        assertEquals("Bearer tok-account-a", commitReq.getHeader("Authorization"))
    }
}
