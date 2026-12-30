package com.juziss.localmediahub.performance

import com.google.gson.Gson
import com.juziss.localmediahub.data.Block
import com.juziss.localmediahub.data.BrowseResult
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.ReadingStatus
import com.juziss.localmediahub.data.ScrollModeChapter
import com.juziss.localmediahub.data.Tag
import com.juziss.localmediahub.data.ReaderScrollIndex
import com.juziss.localmediahub.viewmodel.BrowseState
import com.juziss.localmediahub.viewmodel.visibleBrowseItems
import kotlin.system.measureNanoTime
import org.junit.Assert.assertEquals
import org.junit.Test

/** Extract the JSON lines prefixed with ANDROID_WORKLOAD from Gradle's test-result XML. */
internal fun reportWorkload(name: String, vararg values: Pair<String, Any>) {
    println("ANDROID_WORKLOAD " + Gson().toJson(linkedMapOf("case" to name, *values)))
}

private class ReadCounter<T>(private val items: List<T>) : AbstractList<T>() {
    var reads = 0
    override val size: Int get() = items.size
    override fun get(index: Int): T {
        reads++
        return items[index]
    }
}

class MediaStressTest {
    @Test fun browseFilteredDirectory() {
        val active = Tag("target", "优先")
        val match = ReadCounter(listOf(active))
        val other = ReadCounter(listOf(Tag("other", "其他")))
        val tags = (0 until 100_000).associate { "dir/$it" to if (it % 5 == 0) match else other }
        val files = ReadCounter(List(20_000) { i ->
            MediaFile("$i.txt", "/dir/$i", "dir/$i", 1024, "v1",
                if (i % 3 == 0) "text" else "image", "txt")
        })
        val favorites = (0 until 20_000 step 2).mapTo(HashSet()) { "dir/$it" }
        val state = BrowseState.Browsed(BrowseResult("dir", emptyList(), files))
        val expected = (0 until 20_000 step 30).map { "dir/$it" }
        val timings = mutableListOf<Long>()
        repeat(9) { sample ->
            match.reads = 0
            other.reads = 0
            files.reads = 0
            val result: List<MediaFile>
            val nanos = measureNanoTime {
                result = visibleBrowseItems(state, favorites, true, ReadingStatus.UNREAD, emptyMap(), tags, active).files
            }
            assertEquals(expected, result.map { it.relativePath })
            assertEquals(3_334, match.reads + other.reads)
            if (sample >= 2) timings += nanos
        }
        reportWorkload("browse", "files" to files.size, "taggedPaths" to tags.size, "results" to expected.size,
            "tagReads" to (match.reads + other.reads), "fileReads" to files.reads, "nanoseconds" to timings)
    }

    @Test fun readerContinuousScroll() {
        val blocks = List(48) { Block(type = "text", value = "第 $it 段") }
        val chapters = ReadCounter(List(2_000) { ScrollModeChapter(it, "第 $it 章", blocks) })
        val samples = 6_000
        val timings = mutableListOf<Long>()
        var sum = 0L
        repeat(9) { sample ->
            chapters.reads = 0
            sum = 0L
            val nanos = measureNanoTime {
                val index = ReaderScrollIndex(chapters)
                repeat(samples) { offset ->
                    // 100,000 lazy items including the title and separator of every chapter.
                    val item = (offset * 16) % 100_000
                    sum += index.computeOverallPercent(item, offset % 100, 100, chapters.size, 0)
                }
            }
            if (sample >= 2) timings += nanos
        }
        assertEquals(284_976L, sum)
        assertEquals(chapters.size, chapters.reads)
        reportWorkload("reader", "chapters" to chapters.size, "positions" to samples, "chapterReads" to chapters.reads,
            "percentChecksum" to sum, "nanoseconds" to timings)
    }
}
