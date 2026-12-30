package com.juziss.localmediahub.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.unit.dp
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.juziss.localmediahub.R
import com.juziss.localmediahub.ui.component.browse.BrowseContentState
import com.juziss.localmediahub.ui.component.browse.BrowseStateContent
import com.juziss.localmediahub.viewmodel.BrowseItems
import com.juziss.localmediahub.viewmodel.BrowseState
import com.juziss.localmediahub.viewmodel.SortOrder
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class BrowseStateContentTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<ComponentActivity>()

    private fun show(
        state: BrowseState,
        items: BrowseItems = BrowseItems(),
        onResetFilters: () -> Unit = {},
        onRetry: () -> Unit = {},
    ) {
        composeRule.setContent {
            BrowseStateContent(
                browseState = state,
                items = items,
                onResetFilters = onResetFilters,
                state = BrowseContentState(SortOrder.NAME_ASC, SortOrder.NAME_ASC, "", null),
                isSystemBrowse = false,
                tags = emptyList(),
                activeTagFilter = null,
                onVideoClick = {}, onImageClick = { _, _ -> }, onTextClick = {},
                onToggleFavorite = {}, isFavorite = { false },
                onFileLongClick = {}, onFolderLongClick = {},
                onRetry = onRetry,
                onBrowseFolder = { _, _ -> },
                onBrowseSystemPath = { _, _ -> },
                onActiveTagFilterChange = {},
                onSaveScrollPosition = { _, _ -> },
                onConsumeRestoreScroll = {},
                getScrollPosition = { 0 },
                getThumbnailUrl = { "" },
                innerPadding = androidx.compose.foundation.layout.PaddingValues(0.dp),
            )
        }
    }

    @Test
    fun emptyFavoritesOfferAFilterReset() {
        var reset = false
        show(BrowseState.RootFolders(emptyList()), BrowseItems(filtered = true), onResetFilters = { reset = true })
        composeRule.onNodeWithText(composeRule.activity.getString(R.string.browse_no_matches)).assertExists()
        composeRule.onNodeWithText(composeRule.activity.getString(R.string.browse_filter_reset)).performClick()
        assertTrue(reset)
    }

    @Test
    fun error_state_retry_button_invokes_onRetry() {
        var retried = false
        show(BrowseState.Error("boom"), onRetry = { retried = true })
        val retry = composeRule.activity.getString(R.string.browse_retry)
        composeRule.onNodeWithText(retry).performClick()
        assertTrue(retried)
    }
}
