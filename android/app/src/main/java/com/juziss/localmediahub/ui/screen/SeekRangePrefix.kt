package com.juziss.localmediahub.ui.screen

import androidx.media3.datasource.DataSpec

private const val BLOCK_SIZE = 64 * 1024
internal const val SEEK_RANGE_BYTES = 24 * BLOCK_SIZE
private const val RETENTION_MS = 12_000L

/**
 * A contiguous interval of validated bytes. The owning DataSource serializes
 * reads and may pass in an evicted slot from the same resource. Storage can
 * move between slots, but the new interval always starts with zero valid bytes.
 */
internal class SeekRangePrefix(
    spec: DataSpec, val modified: String, val length: Long, val created: Long,
    evicted: SeekRangePrefix? = null,
) {
    private val blocks: ArrayDeque<ByteArray> = evicted?.blocks ?: ArrayDeque()
    var spec = spec
        private set
    private var validatedAt = created

    // Replaying bytes must never keep them alive indefinitely. Even with
    // a matching (second-resolution) server timestamp, cap age at 24 s.
    fun expired(time: Long) = time - validatedAt >= RETENTION_MS || time - created >= 2 * RETENTION_MS

    fun revalidate(time: Long) {
        if (!expired(time)) validatedAt = time
    }

    var count = 0
        private set

    val end: Long get() = spec.position + count
    fun covers(at: Long) = at >= spec.position && at < end

    // Slide two contiguous full slots as one window. A block moving
    // into the older slot inherits its earlier expiry, never a new TTL.
    private fun rotate(first: ByteArray): ByteArray {
        spec = spec.subrange(BLOCK_SIZE.toLong())
        val old = blocks.removeFirst()
        blocks.add(first)
        return old
    }

    fun append(
        buffer: ByteArray, offset: Int, size: Int, keepFrom: Long = spec.position,
        retryHead: SeekRangePrefix? = null,
    ) {
        var copied = 0
        while (copied < size) {
            // A later seek can start deep inside a full interval. Recycle
            // only whole blocks preceding that seek, only as new verified
            // bytes arrive. Sequential playback cannot move its own start.
            if (count == SEEK_RANGE_BYTES) {
                if (keepFrom - spec.position < BLOCK_SIZE) break
                val spare = retryHead?.rotate(blocks.first()) ?: blocks.first()
                rotate(spare)
                count -= BLOCK_SIZE
            }
            // Recycled storage may be larger than this new prefix.
            // Publish each byte through count only after overwriting it.
            val block = count / BLOCK_SIZE
            if (block == blocks.size) blocks.add(ByteArray(BLOCK_SIZE))
            val index = count % BLOCK_SIZE
            val n = minOf(size - copied, BLOCK_SIZE - index)
            buffer.copyInto(blocks[block], index, offset + copied, offset + copied + n)
            count += n
            copied += n
        }
    }

    fun read(position: Long, buffer: ByteArray, offset: Int, size: Int): Int {
        val index = (position - spec.position).toInt()
        val start = index % BLOCK_SIZE
        val n = minOf(size, count - index, BLOCK_SIZE - start)
        blocks[index / BLOCK_SIZE].copyInto(buffer, offset, start, start + n)
        return n
    }
}
