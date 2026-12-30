package com.juziss.localmediahub.data

import com.google.gson.Gson
import com.juziss.localmediahub.network.ServerConfig
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Test

class ChapterCacheTest {
    private val key = ChapterKey("/books/story", 0, 1L, 1L)
    private val content = BookChapterContent("", listOf(Block("text", "a")))
    private val part = content.copy(partial = true)

    @Test fun incompleteChaptersAreHiddenAndLateBytesEvictTheOldest() {
        val cache = ChapterCache(maxBytes = 140)
        val other = key.copy(index = 1)
        cache.put(other, content)
        val ticket = cache.put(key, part, total = 2)
        assertNull(cache[key])
        cache.append(key, ticket, 1, content.blocks)
        assertEquals(content.blocks + content.blocks, cache[key]?.blocks)
        assertFalse(cache[key]!!.partial)
        assertNull(cache[other])
        assertEquals(1, part.blocks.size)
    }

    @Test fun oversizeAppendDoesNotEvictUnrelatedEntriesOrCorruptAccounting() {
        val cache = ChapterCache(maxBytes = 120)
        val other = key.copy(index = 1)
        cache.put(other, content)
        val ticket = cache.put(key, part, total = 3)
        cache.append(key, ticket, 1, content.blocks + content.blocks)
        assertNull(cache[key])
        assertSame(content, cache[other])
        cache.put(key, content)
        cache.put(key.copy(index = 2), content)
        assertNull(cache[other])
        assertSame(content, cache[key])
    }

    @Test fun staleAndOutOfOrderSegmentsCannotCompleteAReplacement() {
        val cache = ChapterCache()
        val first = cache.put(key, part, total = 2)
        val second = cache.put(key, part, total = 2)
        cache.append(key, first, 1, content.blocks)
        cache.append(key, second, 0, content.blocks)
        assertNull(cache[key])
        cache.append(key, second, 1, content.blocks)
        assertEquals(2, cache[key]?.blocks?.size)
        assertNull(cache[key.copy(linkVersion = 2L)])
        assertNull(cache[key.copy(serverVersion = 2L)])
    }

    @Test fun serverOrCredentialChangesRotateIdentityAndNoSecretEntersTheKey() {
        val config = ServerConfig()
        config.setBaseUrl("http://example.test")
        val server = config.mediaVersion
        config.setBaseUrl("http://example.test/")
        config.setToken("")
        assertEquals(server, config.mediaVersion)
        config.setToken("a")
        config.setToken("a")
        assertEquals(server + 1, config.mediaVersion)
        config.setToken("")
        config.setBaseUrl("http://other.test")
        assertEquals(server + 3, config.mediaVersion)
    }

    @Test fun partialIsLocalMetadataOnly() {
        val gson = Gson()
        assertEquals(gson.toJson(content), gson.toJson(part))
        assertFalse(gson.fromJson(gson.toJson(part), BookChapterContent::class.java).partial)
    }
}
