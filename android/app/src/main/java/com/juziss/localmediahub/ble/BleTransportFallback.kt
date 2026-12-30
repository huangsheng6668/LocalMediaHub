package com.juziss.localmediahub.ble

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull
import javax.inject.Singleton

/**
 * Reassembles the big-endian CHUNK frames from the paired PC. The peer's
 * 16-bit size hint can wrap. Enforce [maxStreamBytes] on accumulated bytes.
 *
 * CHUNK frames carry no request id. A coroutine mutex serializes exchanges
 * across all repositories sharing this engine. The short state lock protects
 * frame delivery on the GATT binder thread. Neither dispatch nor completion
 * callbacks execute under that lock.
 *
 * [nowMs] is injectable for tests. Late frames consume the [maxAttempts]
 * budget. [fetchJson] also has an absolute deadline for a silent peer.
 */
@Singleton
class BleTransportFallback(
    private val nowMs: () -> Long = { System.currentTimeMillis() },
    private val frameTimeoutMs: Long = DEFAULT_FRAME_TIMEOUT_MS,
    private val maxAttempts: Int = DEFAULT_MAX_ATTEMPTS,
    private val maxStreamBytes: Int = MAX_STREAM_BYTES,
) {

    private val exchanges = Mutex()
    private val stateLock = Any()
    private var pending: CompletableDeferred<ByteArray?>? = null

    /** Chunks indexed by their wire order. Retransmitted indexes are ignored. */
    private val chunkBuffer: MutableMap<Int, ByteArray> = LinkedHashMap()

    /** Last seen `TotalChunks` for the in-flight chapter batch. */
    private var totalChunks: Int = 0

    /**
     * Baseline for the per-frame timeout check. Seeded from [nowMs] at
     * construction so that the FIRST arriving frame is also deadline-checked
     * (the timer effectively starts when the chapter request is dispatched —
     * modeled here as engine creation). Updated to each frame's arrival time
     * after a successful (non-late) ingest.
     */
    private var lastFrameAtMs: Long = nowMs()

    /** Consecutive timeouts observed so far. */
    private var attemptsUsed: Int = 0

    /**
     * Sticky flag set once [attemptsUsed] reaches [maxAttempts]. Stays set
     * until an explicit [reset] so callers can observe the failure even after
     * the buffer is cleared.
     */
    private var exhausted: Boolean = false

    /**
     * Phase 9 (M-9): bytes currently held in [chunkBuffer]. Maintained on
     * insert / reset so the cap check in [onFrameReceived] is O(1); exposed
     * read-only via [bufferedByteCount].
     */
    private var bufferedBytes: Int = 0

    /** Returns the ordered bytes only on the frame that completes this transfer. */
    fun onFrameReceived(frame: ByteArray): ByteArray? {
        val payload = BleProtocol.decodeFrame(frame)?.payload ?: return null
        if (payload.isEmpty()) return null
        if (payload[0] != BleProtocol.CMD_JSON_CHUNK) return null

        // Minimum header = CmdID(1) + TotalChunks(2) + ChunkIndex(2)
        //                 + TotalBlocks(2) + ChunkLen(2) = 9 bytes.
        if (payload.size < 9) return null

        val total = readUint16BE(payload, 1)
        val index = readUint16BE(payload, 3)
        val chunkLen = readUint16BE(payload, 7)
        if (chunkLen != payload.size - 9) return null // length field must match bytes present
        if (index >= total) return null

        val receiver: CompletableDeferred<ByteArray?>?
        val bytes: ByteArray?
        synchronized(stateLock) {
            val now = nowMs()
            if (now - lastFrameAtMs > frameTimeoutMs) attemptsUsed++
            lastFrameAtMs = now
            if (attemptsUsed >= maxAttempts || (chunkBuffer.isNotEmpty() && total != totalChunks) ||
                (index !in chunkBuffer && chunkLen > maxStreamBytes - bufferedBytes)
            ) {
                // Invalid batch, byte limit or retry exhaustion. Wake only this
                // waiter so it does not spend the rest of the minute waiting.
                receiver = pending
                val timedOut = attemptsUsed >= maxAttempts
                resetLocked()
                exhausted = timedOut
                bytes = null
            } else {
                if (index in chunkBuffer) return null
                totalChunks = total
                chunkBuffer[index] = payload.copyOfRange(9, 9 + chunkLen)
                bufferedBytes += chunkLen
                if (chunkBuffer.size != totalChunks) return null
                receiver = pending ?: return null
                pending = null
                // Every distinct index was range-checked. No sorting or second
                // reconstruction is needed, even for out-of-order deliveries.
                bytes = ByteArray(bufferedBytes)
                var offset = 0
                for (part in 0 until totalChunks) {
                    val chunk = chunkBuffer.getValue(part)
                    chunk.copyInto(bytes, offset)
                    offset += chunk.size
                }
            }
        }
        receiver?.complete(bytes)
        return bytes
    }

    /** The deadline includes time queued behind another request. */
    suspend fun fetchJson(
        @Suppress("UNUSED_PARAMETER") endpoint: Byte,
        @Suppress("UNUSED_PARAMETER") path: String = "",
        @Suppress("UNUSED_PARAMETER") index: Int = 0,
        timeoutMs: Long = DEFAULT_FETCH_TOTAL_TIMEOUT_MS,
        dispatch: () -> Unit = {},
    ): String? {
        val bytes = withTimeoutOrNull(timeoutMs) {
            exchanges.withLock {
                val result = CompletableDeferred<ByteArray?>()
                synchronized(stateLock) {
                    resetLocked()
                    pending = result
                }
                try {
                    // A synchronous platform callback may re-enter onFrameReceived.
                    dispatch()
                    result.await()
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    null
                } finally {
                    synchronized(stateLock) { resetLocked() }
                }
            }
        } ?: return null
        return String(bytes, Charsets.UTF_8)
    }

    /** True once the retry budget has been exhausted by consecutive timeouts. */
    fun isExhausted(): Boolean = synchronized(stateLock) { exhausted }

    /** Number of retry attempts consumed so far. Exposed for tests/diagnostics. */
    fun attemptsUsed(): Int = synchronized(stateLock) { attemptsUsed }

    /**
     * Phase 9 (M-9): bytes currently pinned in the reassembly buffer.
     * Exposed for tests/diagnostics to observe the cap's reset behavior.
     */
    fun bufferedByteCount(): Int = synchronized(stateLock) { bufferedBytes }

    /** Clear all chunk state and retry counters (e.g. on chapter change). */
    fun reset() {
        val receiver = synchronized(stateLock) { pending.also { resetLocked() } }
        receiver?.complete(null)
    }

    private fun resetLocked() {
        chunkBuffer.clear()
        bufferedBytes = 0
        totalChunks = 0
        lastFrameAtMs = nowMs()
        attemptsUsed = 0
        exhausted = false
        pending = null
    }

    private fun readUint16BE(buf: ByteArray, offset: Int): Int =
        ((buf[offset].toInt() and 0xFF) shl 8) or (buf[offset + 1].toInt() and 0xFF)

    companion object {
        // A slow stream may make progress beyond four frame intervals.
        private const val DEFAULT_FRAME_TIMEOUT_MS = 5_000L
        private const val DEFAULT_MAX_ATTEMPTS = 4

        // Long manifests need more time than a single frame. A silent
        // connection is bounded by this total deadline.
        const val DEFAULT_FETCH_TOTAL_TIMEOUT_MS = 60_000L

        /**
         * Phase 9 (M-9): hard ceiling on the bytes a single reassembled
         * stream may pin — 8 MiB. Real-device finding: single-chapter txt
         * novels (no chapter markers match) push the WHOLE book through one
         * chapter request; the original 1 MiB cap hard-blocked anything
         * larger with a silent reset. The declared-TotalBytes wire field is
         * uint16 and wraps past 64KB, so it is advisory only — this ACCUMULATED
         * byte cap is the binding memory guard.
         */
        const val MAX_STREAM_BYTES = 8_388_608
    }
}
