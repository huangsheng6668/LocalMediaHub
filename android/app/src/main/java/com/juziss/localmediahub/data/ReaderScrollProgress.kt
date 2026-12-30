package com.juziss.localmediahub.data

/**
 * Built once per loaded chapter window. Every chapter contributes a title,
 * its blocks and a separator. Chapter numbers need not start at zero.
 */
internal class ReaderScrollIndex(chapters: List<ScrollModeChapter>) {
    private val starts = IntArray(chapters.size + 1)
    private val numbers = IntArray(chapters.size)

    init {
        chapters.forEachIndexed { i, chapter ->
            numbers[i] = chapter.chapterIndex
            starts[i + 1] = starts[i] + chapter.blocks.size + 2
        }
    }

    private fun slot(itemIndex: Int): Int {
        if (itemIndex !in 0 until starts.last()) return -1
        val found = starts.binarySearch(itemIndex)
        return if (found >= 0) found else -found - 2
    }

    fun chapterAt(itemIndex: Int): Int? = numbers.getOrNull(slot(itemIndex))

    data class Position(val chapter: Int, val block: Int, val blockCount: Int)

    fun position(itemIndex: Int): Position? {
        val i = slot(itemIndex)
        if (i < 0) return null
        val count = starts[i + 1] - starts[i] - 2
        val block = (itemIndex - starts[i] - 1).coerceIn(0, (count - 1).coerceAtLeast(0))
        return Position(numbers[i], block, count)
    }

    fun computeOverallPercent(
        firstVisibleIndex: Int,
        firstVisibleScrollOffset: Int,
        firstVisibleItemHeight: Int,
        totalChaptersCount: Int,
        fallbackChapterIndex: Int,
    ): Int {
        if (numbers.isEmpty() || totalChaptersCount <= 0) return 0
        val i = slot(firstVisibleIndex)
        val bookPosition = if (i < 0) fallbackChapterIndex.toFloat() else {
            val subItem = (firstVisibleScrollOffset.toFloat() / firstVisibleItemHeight.coerceAtLeast(1))
                .coerceIn(0f, 1f)
            val fraction = (firstVisibleIndex - starts[i] + subItem) / (starts[i + 1] - starts[i])
            numbers[i] + fraction
        }
        return (bookPosition / totalChaptersCount * 100).toInt().coerceIn(0, 100)
    }
}
