package com.juziss.localmediahub.data

import com.google.gson.reflect.TypeToken
import com.juziss.localmediahub.ble.BleProtocol
import com.juziss.localmediahub.network.NetworkResult
import java.net.URLEncoder
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch

/** Owns the differing chapter representations and cache, independent of HTTP and GATT execution. */
internal class ChapterSource(
    private val transport: MediaFailover,
    private val currentKey: (String, Int) -> ChapterKey,
) {
    private val cache = ChapterCache()
    private val blocksType = object : TypeToken<List<Block>>() {}.type

    private data class Segment(val offset: Int, val total: Int, val blocks: List<Block> = emptyList())

    suspend fun chapter(
        path: String,
        index: Int,
        onAppend: ((List<Block>) -> Unit)?,
        appendScope: CoroutineScope?,
    ): NetworkResult<BookChapterContent> {
        val key = currentKey(path, index)
        return transport.read<BookChapterContent>(
            route = "books/chapter?path=${URLEncoder.encode(path, "UTF-8")}&index=$index",
            type = BookChapterContent::class.java,
            cached = { cache[key] },
            onHttp = { if (key == currentKey(path, index)) cache.put(key, it) },
        ) {
            if (key != currentKey(path, index)) return@read null
            if (onAppend != null && appendScope != null) segmented(key, onAppend, appendScope)
            else wholeChapter(key)
        }
    }

    // The whole-chapter BLE endpoint carries a block array without the title.
    private suspend fun wholeChapter(key: ChapterKey): BookChapterContent? {
        val blocks = transport.fetch<List<Block>>(
            BleProtocol.ENDPOINT_BOOK_CHAPTER, key.path, key.index, blocksType,
        ) ?: return null
        if (key != currentKey(key.path, key.index)) return null
        return BookChapterContent(title = "", blocks = blocks).also { cache.put(key, it) }
    }

    private suspend fun segment(key: ChapterKey, offset: Int): Segment? =
        transport.fetch(
            BleProtocol.ENDPOINT_BOOK_CHAPTER_SEGMENT, key.path, key.index, Segment::class.java, offset,
        )

    /** Show the first segment immediately. The caller owns the remaining work and can cancel it. */
    private suspend fun segmented(
        key: ChapterKey,
        onAppend: (List<Block>) -> Unit,
        scope: CoroutineScope,
    ): BookChapterContent? {
        val (path, index) = key
        val first = segment(key, 0) ?: return null
        if (first.offset != 0 || first.blocks.size > first.total ||
            (first.blocks.isEmpty() && first.total > 0) || key != currentKey(path, index)
        ) return null
        var offset = first.blocks.size
        val content = BookChapterContent("", first.blocks, partial = offset < first.total)
        val ticket = cache.put(key, content, first.total)
        if (offset < first.total) {
            scope.launch {
                while (offset < first.total && key == currentKey(path, index) && transport.connected) {
                    val next = segment(key, offset) ?: break
                    if (key != currentKey(path, index) || next.offset != offset ||
                        next.total != first.total || next.blocks.isEmpty() || next.blocks.size > first.total - offset
                    ) break
                    cache.append(key, ticket, offset, next.blocks)
                    onAppend(next.blocks)
                    offset += next.blocks.size
                }
            }
        }
        return content
    }
}
