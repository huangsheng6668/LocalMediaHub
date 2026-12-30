package com.juziss.localmediahub.performance

import androidx.activity.ComponentActivity
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.layout
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.unit.dp
import com.juziss.localmediahub.R
import com.juziss.localmediahub.ui.screen.BufferingBadge
import kotlinx.coroutines.delay
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class BufferingIndicatorTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test fun replaySixLongBuffersOnANarrowScreen() {
        val buffering = mutableStateOf(false)
        val reconnecting = mutableStateOf(false)
        val label = compose.activity.getString(R.string.player_buffering)
        fun normal() = compose.onNodeWithContentDescription(label)
        val retry = compose.onNodeWithContentDescription(compose.activity.getString(R.string.player_reconnecting))
        var oldMeasures = 0
        var newMeasures = 0
        val oldProbe = probe { oldMeasures++ }
        val newProbe = probe { newMeasures++ }
        compose.setContent {
            Box(Modifier.width(110.dp), contentAlignment = Alignment.Center) {
                RoundSixBadge(buffering, label, oldProbe)
                BufferingBadge(buffering, reconnecting, newProbe)
            }
        }
        compose.runOnIdle {
            assertTrue(newMeasures > 0)
            newMeasures = 0 // Exclude the initial mount.
        }
        val clock = compose.mainClock
        clock.autoAdvance = false
        // Dispatch snapshotFlow before the large virtual-time jump, even if the
        // Android main looper is paused. Keep the first frame inside each wait.
        fun setBuffering(value: Boolean) {
            compose.runOnIdle {
                buffering.value = value
                Snapshot.sendApplyNotifications()
            }
            clock.advanceTimeByFrame()
            compose.waitForIdle()
        }
        setBuffering(true)
        clock.advanceTimeBy(224)
        setBuffering(false)
        clock.advanceTimeBy(464)
        normal().assertDoesNotExist()

        // R6 device waits, using the virtual clock. Measure the badge content, not its parent.
        val waits = listOf(2251L, 365L, 2134L, 579L, 2245L, 368L)
        for (wait in waits) {
            setBuffering(true)
            clock.advanceTimeBy(224)
            normal().assertDoesNotExist()
            clock.advanceTimeBy(112)
            normal().assertIsDisplayed()
            clock.advanceTimeBy(wait - 352, ignoreFrameDuration = true)
            setBuffering(false)
            clock.advanceTimeBy(464)
            normal().assertDoesNotExist()
        }
        reportWorkload("buffer-layout", "waits" to waits.size,
            "v164TextMeasures" to oldMeasures, "v165BadgeMeasures" to newMeasures)
        assertTrue(oldMeasures >= waits.size)
        assertEquals(0, newMeasures)

        setBuffering(true)
        clock.advanceTimeBy(336)
        normal().assertIsDisplayed()
        compose.runOnIdle { reconnecting.value = true }
        clock.advanceTimeByFrame()
        normal().assertDoesNotExist()
        val semantics = retry.assertIsDisplayed().fetchSemanticsNode().config
        assertEquals(LiveRegionMode.Polite, semantics[SemanticsProperties.LiveRegion])
        assertEquals(ProgressBarRangeInfo.Indeterminate, semantics[SemanticsProperties.ProgressBarRangeInfo])
        setBuffering(false)
        clock.advanceTimeBy(48)
        retry.assertDoesNotExist()
        assertEquals(0, newMeasures)
    }
}

private fun probe(count: () -> Unit) = Modifier.layout { measurable, constraints ->
    count()
    val child = measurable.measure(constraints)
    layout(child.width, child.height) { child.placeRelative(0, 0) }
}

// R6 visual subtree while online, without duplicate accessibility announcements.
@Composable
private fun RoundSixBadge(buffering: State<Boolean>, label: String, probe: Modifier) {
    var visible by remember { mutableStateOf(false) }
    LaunchedEffect(buffering.value) {
        if (buffering.value) delay(300)
        visible = buffering.value
    }
    AnimatedVisibility(visible = visible, enter = fadeIn(), exit = fadeOut()) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            modifier = Modifier.background(Color.Black.copy(alpha = 0.7f), RoundedCornerShape(16.dp))
                .padding(horizontal = 16.dp, vertical = 12.dp),
        ) {
            CircularProgressIndicator(Modifier.size(24.dp), color = Color.White, strokeWidth = 2.dp)
            Text(label, modifier = probe, color = Color.White)
        }
    }
}
