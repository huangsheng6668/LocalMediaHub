package com.juziss.localmediahub.performance

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.composed
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.click
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import com.juziss.localmediahub.ui.component.VerticalScrollbar
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/** Count real scrollbar work while the image preview list moves, after first layout. */
@RunWith(RobolectricTestRunner::class)
class GalleryRenderTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test fun scrollThroughImages() {
        var measures = 0
        var placements = 0
        var updates = 0
        lateinit var state: LazyListState
        val probe = Modifier.composed {
            SideEffect { updates++ }
            Modifier.layout { measurable, constraints ->
                measures++
                val child = measurable.measure(constraints)
                layout(child.width, child.height) {
                    placements++
                    child.placeRelative(0, 0)
                }
            }
        }
        compose.setContent {
            state = rememberLazyListState()
            Box(Modifier.size(300.dp, 460.dp)) {
                LazyColumn(state = state) {
                    items(200) { Box(Modifier.height(120.dp)) }
                }
                VerticalScrollbar(state, 200, Modifier.align(Alignment.CenterEnd).fillMaxHeight().then(probe))
            }
        }
        compose.runOnIdle { measures = 0; placements = 0; updates = 0 }
        repeat(120) {
            compose.runOnIdle { state.dispatchRawDelta(8f) }
        }
        compose.runOnIdle {
            assertTrue(state.firstVisibleItemIndex > 0)
            assertTrue("unexpected repeated scrollbar measurements: $measures", measures <= 1)
            assertTrue("unexpected repeated scrollbar placements: $placements", placements <= 1)
            reportWorkload("gallery-render", "scrollSteps" to 120, "index" to state.firstVisibleItemIndex,
                "offset" to state.firstVisibleItemScrollOffset, "measures" to measures,
                "placements" to placements, "updates" to updates)
        }
    }

    @Test fun quickTapStillSeeksAfterRelease() {
        lateinit var state: LazyListState
        compose.setContent {
            state = rememberLazyListState()
            Box(Modifier.size(300.dp, 460.dp)) {
                LazyColumn(state = state) {
                    items(200) { Box(Modifier.height(120.dp)) }
                }
                VerticalScrollbar(
                    state, 200, Modifier.align(Alignment.CenterEnd).fillMaxHeight().testTag("track"),
                )
            }
        }
        compose.onNodeWithTag("track").performTouchInput { click(center) }
        compose.runOnIdle { assertTrue(state.firstVisibleItemIndex in 98..100) }
    }
}
