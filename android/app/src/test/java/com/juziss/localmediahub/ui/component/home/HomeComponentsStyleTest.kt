package com.juziss.localmediahub.ui.component.home

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Surface
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.juziss.localmediahub.data.LastBrowseLocation
import com.juziss.localmediahub.network.NetworkResult
import com.juziss.localmediahub.ui.theme.LocalMediaHubTheme
import com.juziss.localmediahub.viewmodel.HomeUiState
import com.juziss.localmediahub.viewmodel.LibrarySummary
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class HomeComponentsStyleTest {

    @get:Rule
    val composeRule = createAndroidComposeRule<ComponentActivity>()

    @Test
    fun library_card_renders_under_refined_theme() {
        composeRule.setContent {
            LocalMediaHubTheme(themeKey = "DAY") {
                LibraryCard(
                    library = LibrarySummary(name = "电影库", path = "/srv/movies"),
                    onClick = {},
                )
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("电影库").assertIsDisplayed()
    }

    @Test
    fun section_header_renders_semi_bold() {
        composeRule.setContent {
            LocalMediaHubTheme(themeKey = "DAY") {
                SectionHeader(title = "媒体库", subtitle = "4 个库")
            }
        }
        composeRule.waitForIdle()
        composeRule.onNodeWithText("媒体库").assertIsDisplayed()
        composeRule.onNodeWithText("4 个库").assertIsDisplayed()
    }

    @Test
    fun refresh_keeps_continue_favorites_and_downloads_available() {
        val uiState = HomeUiState(
            serverLabel = "https://demo.local",
            lastBrowseLocation = LastBrowseLocation(
                path = "/srv/movies",
                title = "电影",
                isSystemBrowse = false,
            ),
        )
        composeRule.setContent {
            LocalMediaHubTheme(themeKey = "DAY") {
                Surface(modifier = Modifier.fillMaxSize()) {
                    HeroCard(
                        uiState = uiState,
                        onResumeBrowse = {},
                        onOpenFavorites = {},
                        downloadCount = 0,
                        onOpenDownloads = {},
                        onOpenWeb = {},
                        onRetry = {},
                    )
                }
            }
        }
        composeRule.waitForIdle()
        composeRule.onAllNodesWithText("继续浏览 电影").assertCountEquals(1)
        composeRule.onAllNodesWithText("查看我的最爱").assertCountEquals(1)
        composeRule.onAllNodesWithText("离线已下载").assertCountEquals(1)
        composeRule.onAllNodesWithText("正在刷新媒体库…").assertCountEquals(1)
        composeRule.onAllNodesWithText("媒体库已更新").assertCountEquals(0)
    }

    @Test
    fun failed_refresh_shows_retry_and_downloads() {
        var retried = false
        var openedDownloads = false
        val unauthorized = NetworkResult.Error("Server returned 401", code = 401)
        composeRule.setContent {
            LocalMediaHubTheme(themeKey = "DAY") {
                HeroCard(
                    uiState = HomeUiState(
                        serverLabel = "https://demo.local",
                        isLoading = false,
                        libraryError = unauthorized,
                        collectionError = unauthorized,
                    ),
                    onResumeBrowse = {},
                    onOpenFavorites = {},
                    downloadCount = 1,
                    onOpenDownloads = { openedDownloads = true },
                    onOpenWeb = {},
                    onRetry = { retried = true },
                )
            }
        }
        composeRule.onNodeWithText("刷新失败").assertIsDisplayed()
        composeRule.onNodeWithText("请重新连接并检查访问令牌。").assertIsDisplayed()
        composeRule.onAllNodesWithText("媒体库已更新").assertCountEquals(0)
        composeRule.onNodeWithText("重试").performClick()
        composeRule.onNodeWithText("离线已下载").performClick()
        assertTrue(retried)
        assertTrue(openedDownloads)
    }
}
