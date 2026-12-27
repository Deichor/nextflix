package com.nextflix.tv.feature.subtitles

import kotlinx.coroutines.test.runTest
import okhttp3.Protocol
import okhttp3.Request
import okhttp3.Response
import okhttp3.ResponseBody.Companion.toResponseBody
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class SubtitleAnswerTest {
    private fun answer(vararg headers: Pair<String, String>, code: Int = 200, body: String = "WEBVTT\n\n00:01.000 --> 00:02.000\nbir") =
        Response.Builder()
            .request(Request.Builder().url("http://127.0.0.1/api/subtitles/file?id=a").build())
            .protocol(Protocol.HTTP_1_1).code(code).message("")
            .apply { headers.forEach { (k, v) -> header(k, v) } }
            .body(body.toResponseBody())
            .build()

    @Test
    fun readsTheProvenAndSyncHeaders() = runTest {
        for (proven in listOf("yes", "checking", "no")) {
            val f = SubtitleRepository.read(answer("X-Subtitle-Sync" to "proven", "X-Subtitle-Proven" to proven))
            assertEquals(proven, f.proven)
            assertEquals("proven", f.sync)
            assertEquals(listOf("bir"), f.cues.map { it.text })
        }
        // Header names in any case, as HTTP allows
        assertEquals("no", SubtitleRepository.read(answer("x-subtitle-proven" to "no")).proven)
    }

    @Test
    fun anOlderServerSendsNone() = runTest {
        val f = SubtitleRepository.read(answer("X-Subtitle-Sync" to "synced"))
        assertEquals("", f.proven)
        assertEquals("synced", f.sync)
        val error = SubtitleRepository.read(answer(code = 502, body = "{\"ai\": true}"))
        assertEquals("", error.proven)
        assertTrue(error.failed && error.ai && error.cues.isEmpty())
    }
}
