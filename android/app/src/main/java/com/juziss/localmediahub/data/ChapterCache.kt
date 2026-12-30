package com.juziss.localmediahub.data

/** The generations isolate servers, credentials and BLE peers without retaining secrets. */
internal data class ChapterKey(
    val path: String,
    val index: Int,
    val serverVersion: Long,
    val linkVersion: Long,
)

internal fun MediaRepository.chapterKey(path: String, index: Int) =
    ChapterKey(path, index, chapterServerVersion, chapterLinkVersion)

/**
 * Access-ordered chapter cache. Pending BLE data consumes the same budget as
 * completed entries. An old stream cannot append into a newer request's copy.
 */
internal class ChapterCache(
    private val maxEntries: Int = 16,
    private val maxBytes: Long = 8L * 1024 * 1024,
) {
    private class Entry(
        val total: Int,
        val content: BookChapterContent,
        val pending: MutableList<Block>?,
        var bytes: Long,
    ) {
        val ticket = Any()
    }

    private val entries = LinkedHashMap<ChapterKey, Entry>(16, 0.75f, true)
    private var bytes = 0L

    private fun estimate(blocks: List<Block>) = blocks.sumOf {
        48L + 2L * (it.value?.length ?: 0) + 2L * (it.src?.length ?: 0)
    }

    @Synchronized
    fun clear() {
        entries.clear()
        bytes = 0L
    }

    @Synchronized
    operator fun get(key: ChapterKey): BookChapterContent? {
        val entry = entries[key] ?: return null
        return entry.content.takeIf { it.blocks.size == entry.total }
    }

    @Synchronized
    fun put(key: ChapterKey, content: BookChapterContent, total: Int = content.blocks.size): Any? {
        entries.remove(key)?.let { bytes -= it.bytes }
        val size = estimate(content.blocks) + 2L * content.title.length
        if (size > maxBytes || content.blocks.size > total ||
            (content.partial && content.blocks.size == total)
        ) return null
        val pending = if (content.blocks.size < total) content.blocks.toMutableList() else null
        val stored = if (pending == null) content else BookChapterContent(content.title, pending)
        val entry = Entry(total, stored, pending, size)
        entries[key] = entry
        bytes += size
        trim()
        return entry.ticket
    }

    @Synchronized
    fun append(key: ChapterKey, ticket: Any?, offset: Int, more: List<Block>) {
        val entry = entries[key] ?: return
        val blocks = entry.pending ?: return
        if (entry.ticket !== ticket || offset != blocks.size || more.size > entry.total - offset) return
        val extra = estimate(more)
        if (entry.bytes + extra > maxBytes) {
            entries.remove(key)
            bytes -= entry.bytes
            return
        }
        blocks.addAll(more)
        entry.bytes += extra
        bytes += extra
        trim()
    }

    private fun trim() {
        val it = entries.values.iterator()
        while (it.hasNext() && (entries.size > maxEntries || bytes > maxBytes)) {
            bytes -= it.next().bytes
            it.remove()
        }
    }
}
