package com.juziss.localmediahub.ui.screen

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.ui.theme.LocalMediaHubTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class MediaControlsTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun previewOpensAtSelectedImageWithoutReportingTheFirstOne() {
        val files = listOf("一", "二", "三").map {
            MediaFile("$it.png", "/gallery/$it.png", "$it.png", 10, "", "image", "png")
        }
        val visible = mutableListOf<String>()
        val fixture = "android.resource://${compose.activity.packageName}/${R.drawable.ic_player_pip}"
        compose.setContent {
            LocalMediaHubTheme(themeKey = "NIGHT") {
                ImagePreviewScreen(
                    currentFile = files[1],
                    imageList = files,
                    onBack = {},
                    getOriginalUrl = { fixture },
                    onImageVisible = { visible.add(it.name) },
                )
            }
        }
        compose.onNodeWithText("二.png").assertIsDisplayed()
        compose.onNodeWithText("第 2 张，共 3 张").assertIsDisplayed()
        compose.runOnIdle { assertEquals(listOf("二.png"), visible) }
        compose.onNodeWithText("放大 2 倍").performClick()
        compose.onNodeWithText("恢复原大小").performClick()
        compose.onNodeWithContentDescription("下一张").performClick()
        compose.onNodeWithText("三.png").assertIsDisplayed()
        compose.onNodeWithContentDescription("下一张").assertIsNotEnabled()
        compose.onNodeWithContentDescription("上一张").performClick()
        compose.onNodeWithText("二.png").assertIsDisplayed()
    }

    @Test
    fun emptySiblingListKeepsTheRequestedFileAndDisablesNavigation() {
        val file = MediaFile("photo.png", "/photo.png", "photo.png", 10, "", "image", "png")
        compose.setContent {
            LocalMediaHubTheme(themeKey = "DAY") {
                ImagePreviewScreen(file, emptyList(), onBack = {}, getOriginalUrl = { "" })
            }
        }
        compose.onNodeWithText("photo.png").assertIsDisplayed()
        compose.onNodeWithText("第 1 张，共 1 张").assertIsDisplayed()
        compose.onNodeWithContentDescription("上一张").assertIsNotEnabled()
        compose.onNodeWithContentDescription("下一张").assertIsNotEnabled()
        compose.waitUntil(5_000) { compose.onAllNodesWithText("重试").fetchSemanticsNodes().isNotEmpty() }
        compose.onNodeWithText("重试").performClick()
    }

    @Test
    fun sourcePickerShowsBothModesAndSwitchesExplicitly() {
        var hls = false
        compose.setContent {
            LocalMediaHubTheme(themeKey = "DAY") {
                VideoHeader("video.mp4", false, false, onBack = {}, onPip = {}, onSelectSource = { hls = it })
            }
        }
        compose.onNodeWithText("video.mp4").assertIsDisplayed()
        compose.onNodeWithText("原画").performClick()
        compose.onNodeWithText("转码").performClick()
        compose.runOnIdle { assertTrue(hls) }
    }

    @Test
    fun retryButtonShowsPlaybackPosition() {
        var retried = false
        compose.setContent {
            LocalMediaHubTheme(themeKey = "NIGHT") {
                VideoFailurePanel("网络中断", 65_000L, onRetry = { retried = true })
            }
        }
        compose.onNodeWithText("从 1:05 重试").performClick()
        compose.runOnIdle { assertTrue(retried) }
    }
}
