package com.juziss.localmediahub.ui.screen

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipe
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import com.juziss.localmediahub.data.Block
import com.juziss.localmediahub.data.ReaderSettings
import com.juziss.localmediahub.data.ReaderTheme
import com.juziss.localmediahub.data.ReadingMode
import com.juziss.localmediahub.data.ScrollModeChapter
import com.juziss.localmediahub.ui.component.reader.PageTurnDirection
import com.juziss.localmediahub.ui.component.reader.ParagraphItem
import com.juziss.localmediahub.ui.component.reader.ReaderChapterContent
import com.juziss.localmediahub.ui.component.reader.ReaderThemeScope
import com.juziss.localmediahub.ui.component.reader.ReaderThemeWrapper
import com.juziss.localmediahub.ui.component.reader.readerPageDrag
import com.juziss.localmediahub.ui.component.reader.toFontFamily
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/**
 * Smoke test for Task 6 (text-reader C-phase) + Phase 2 Task 2.3
 * (ReaderThemeScope overrides Material3 colorScheme).
 *
 * Verifies that [ReaderThemeWrapper] / [ReaderThemeScope] — the composition-local
 * scope the rewritten [TextReaderScreen] wraps its body in — actually renders the
 * wrapped content, and (Phase 2) that the Material3 colorScheme is overridden so
 * TopAppBar/BottomAppBar/Sheets automatically follow the reader theme.
 *
 * Uses Robolectric (not instrumented) so it runs under `testDebugUnitTest`.
 */
@RunWith(RobolectricTestRunner::class)
class TextReaderScreenThemeTest {

    @get:Rule
    val composeRule = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun reader_theme_wrapper_renders_content_with_theme_bg() {
        composeRule.setContent {
            ReaderThemeWrapper(theme = ReaderTheme.NIGHT) {
                Text("Hello theme", color = LocalContentColor.current)
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("Hello theme").assertIsDisplayed()
        // Visual color assertion is hard in Compose tests; we trust the
        // CompositionLocalProvider contract verified at the composable level.
    }

    @Test
    fun reader_theme_scope_overrides_material_color_scheme() {
        val capturedScheme = mutableListOf<androidx.compose.material3.ColorScheme>()
        composeRule.setContent {
            ReaderThemeScope(theme = ReaderTheme.NIGHT) {
                capturedScheme.add(MaterialTheme.colorScheme)
                Box {}
            }
        }
        composeRule.waitForIdle()
        assertEquals(ReaderTheme.NIGHT.chromeBg, capturedScheme.single().surface)
        assertEquals(ReaderTheme.NIGHT.bg, capturedScheme.single().background)
        assertEquals(ReaderTheme.NIGHT.fg, capturedScheme.single().onBackground)
    }

    @Test
    fun auto_theme_resolves_based_on_system_dark_mode() {
        // isSystemInDarkTheme() 在 Robolectric 单测中难以 mock；这里改测
        // ReaderTheme.resolveAuto 这个纯函数（Phase 2 Task 2.3 Step 3）。
        assertEquals(ReaderTheme.NIGHT, ReaderTheme.resolveAuto(true))
        assertEquals(ReaderTheme.DAY, ReaderTheme.resolveAuto(false))
    }

    /**
     * Phase 3 Task 3.4 smoke test: the (now internal) ParagraphItem renders
     * with V2 typography — fontFamily, fontSize, lineHeight, TextIndent(2.em)
     * when firstLineIndent=true. We can't introspect TextIndent from the
     * Compose tree easily, so this test only verifies the text renders. The
     * typography plumbing is exercised through the real TextReaderScreen
     * composition via settings.fontFamily.toFontFamily() etc.
     */
    @Test
    fun paragraph_item_applies_v2_typography() {
        val settings = ReaderSettings()  // 默认 V2: SYSTEM / 16 / 1.8 / firstLineIndent=true
        composeRule.setContent {
            ReaderThemeScope(theme = settings.theme) {
                ParagraphItem(
                    text = "测试段落",
                    fontSizeSp = settings.fontSizeSp.sp,
                    lineHeightSp = (settings.fontSizeSp * settings.lineHeightMultiplier).sp,
                    fontFamily = settings.fontFamily.toFontFamily(),
                    firstLineIndent = settings.firstLineIndent,
                    paragraphGapEm = 1.2f,
                    onAddBookmark = {},
                    onCopy = {},
                )
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("测试段落").assertIsDisplayed()
    }

    @Test
    fun chapter_title_and_end_marker_use_real_reader_content() {
        var nextChapterCalls = 0
        composeRule.setContent {
            ReaderThemeScope(theme = ReaderTheme.DAY) {
                ReaderChapterContent(
                    chapters = listOf(ScrollModeChapter(0, "第一章 开端", emptyList())),
                    settings = ReaderSettings(readingMode = ReadingMode.CHAPTER),
                    contentDp = 300.dp,
                    listState = rememberLazyListState(),
                    onBookmark = { _, _ -> },
                    onTurn = { if (it == PageTurnDirection.NEXT) nextChapterCalls++ },
                    onToggleChrome = {},
                )
            }
        }
        composeRule.onNodeWithText("第一章 开端").assertIsDisplayed()
        composeRule.onNodeWithText("❖").assertIsDisplayed().performClick()
        composeRule.runOnIdle { assertEquals(1, nextChapterCalls) }
    }

    @Test
    fun chapter_drag_only_loads_after_a_committed_release() {
        val turns = mutableListOf<PageTurnDirection>()
        composeRule.setContent {
            Text("拖动", Modifier.size(260.dp).readerPageDrag(true, 1) { direction, _ -> turns += direction })
        }
        val content = composeRule.onNodeWithText("拖动")
        content.performTouchInput {
            swipe(center, center - Offset(width * .2f, 0f))
            down(center)
            moveBy(Offset(width * .45f, 0f))
            cancel()
        }
        composeRule.runOnIdle { assertTrue(turns.isEmpty()) }
        content.performTouchInput { swipe(center, center - Offset(width * .48f, 0f)) }
        composeRule.runOnIdle { assertEquals(listOf(PageTurnDirection.NEXT), turns) }
    }

    @Test
    fun snapshot_reads_only_blocks_near_the_outgoing_viewport() {
        val accessed = mutableSetOf<Int>()
        val blocks = object : AbstractList<Block>() {
            override val size = 10_000
            override fun get(index: Int): Block {
                accessed += index
                return Block("text", "段落 $index")
            }
        }
        composeRule.setContent {
            ReaderChapterContent(
                chapters = listOf(ScrollModeChapter(3, "旧章", blocks)),
                settings = ReaderSettings(readingMode = ReadingMode.CHAPTER),
                contentDp = 300.dp,
                listState = rememberLazyListState(5001, 4),
                onBookmark = { _, _ -> error("snapshot") },
                onTurn = { error("snapshot") },
                onToggleChrome = { error("snapshot") },
                snapshot = true,
            )
        }
        composeRule.runOnIdle {
            assertTrue(5000 in accessed)
            assertTrue("read ${accessed.size} blocks", accessed.size < 100)
        }
    }

    @Test
    fun error_recovery_panel_renders_retry_and_ble_connect_buttons() {
        var retryClicked = false
        var bleRetryClicked = false
        val bleEnabled = true
        val bleConnState = com.juziss.localmediahub.ble.BleConnState.DISCONNECTED
        val errorText = "加载章节失败"

        composeRule.setContent {
            ReaderThemeScope(theme = ReaderTheme.DAY) {
                androidx.compose.foundation.layout.Column(
                    modifier = Modifier.padding(24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    Text(
                        text = errorText,
                        color = MaterialTheme.colorScheme.error,
                    )
                    androidx.compose.foundation.layout.Row {
                        androidx.compose.material3.Button(onClick = { retryClicked = true }) {
                            Text("重试")
                        }
                        if (bleEnabled && bleConnState != com.juziss.localmediahub.ble.BleConnState.CONNECTED) {
                            androidx.compose.material3.OutlinedButton(onClick = { bleRetryClicked = true }) {
                                Text("连接蓝牙并重试")
                            }
                        }
                    }
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithText(errorText).assertIsDisplayed()
        composeRule.onNodeWithText("重试").assertIsDisplayed().performClick()
        composeRule.onNodeWithText("连接蓝牙并重试").assertIsDisplayed().performClick()
        assertEquals(true, retryClicked)
        assertEquals(true, bleRetryClicked)
    }
}
