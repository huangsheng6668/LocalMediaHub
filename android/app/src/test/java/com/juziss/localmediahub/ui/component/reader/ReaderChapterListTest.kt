package com.juziss.localmediahub.ui.component.reader

import com.juziss.localmediahub.data.BookChapter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Test

class ReaderChapterListTest {
    private val chapters = listOf(
        BookChapter(0, "Prologue"),
        BookChapter(1, "漫游", volume = "冬日"),
        BookChapter(2, "End", volume = "冬日"),
        BookChapter(12, "End of book"),
    )

    @Test fun blankQueryRestoresOriginalList() {
        assertSame(chapters, filterChapters(chapters, "  "))
    }

    @Test fun titleAndVolumeMatchesRetainOrderAndChapterIdentity() {
        assertEquals(listOf(2, 12), filterChapters(chapters, " END ").map { it.index })
        assertEquals(listOf(1, 2), filterChapters(chapters, "冬").map { it.index })
        assertEquals(emptyList<BookChapter>(), filterChapters(chapters, "不存在"))
    }

    @Test fun chapterNumbersAreExactAndOneBased() {
        assertSame(chapters.last(), filterChapters(chapters, " 13 ").single())
        assertSame(chapters.first(), filterChapters(chapters, "1").single())
        assertEquals(emptyList<BookChapter>(), filterChapters(chapters, "0"))
    }
}
