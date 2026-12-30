package com.juziss.localmediahub.performance

import androidx.activity.ComponentActivity
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.layout
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.juziss.localmediahub.R
import com.juziss.localmediahub.ui.component.SeekState
import com.juziss.localmediahub.ui.screen.SeekIndicator
import com.juziss.localmediahub.ui.screen.seekLabel
import com.juziss.localmediahub.ui.screen.seekTarget
import com.juziss.localmediahub.util.formatTime
import kotlin.math.abs
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class SeekIndicatorTest {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    @Test fun targetIsAnchoredAndClampedAtRelease() {
        val seek = SeekState(false, 16_000L, 48_321L)
        assertEquals(64_321L, seek.seekTarget())
        assertEquals(64_321L, seek.seekTarget(-1L))
        assertEquals(60_123L, seek.seekTarget(60_123L))
        assertEquals(0L, seek.copy(offsetMs = -60_000L).seekTarget())
        assertEquals(Long.MAX_VALUE, seek.copy(basePositionMs = Long.MAX_VALUE - 3).seekTarget())
        assertEquals("1:04  +16秒", seek.seekLabel("分", "秒"))
        assertEquals("0:00  -48秒", SeekState(true, -48_000, 48_000).seekLabel("分", "秒"))
        assertEquals("1:01:02  +1分2秒", SeekState(true, 62_000, 3_600_000).seekLabel("分", "秒"))
        assertEquals("0:05  -5m0s", SeekState(true, -300_000, 305_000).seekLabel("m", "s"))
    }

    @Test fun directionAndPositionAreAccessibleOnlyDuringTheGesture() {
        val state = mutableStateOf(SeekState())
        val forward = "快进 1:04  +16秒"
        val rewind = "快退 0:32  -16秒"
        compose.setContent { SeekIndicator(state) }
        compose.onNodeWithContentDescription(forward).assertDoesNotExist()
        compose.runOnIdle { state.value = SeekState(true, 16_000, 48_321) }
        compose.onNodeWithContentDescription(forward).assertIsDisplayed()
        compose.runOnIdle { state.value = SeekState(true, -16_000, 48_321) }
        compose.onNodeWithContentDescription(rewind).assertIsDisplayed()
        compose.runOnIdle { state.value = SeekState() } // ACTION_CANCEL
        compose.onNodeWithContentDescription(rewind).assertDoesNotExist()
        compose.runOnIdle { state.value = SeekState(true, 16_000, 48_321) }
        compose.onNodeWithContentDescription(forward).assertIsDisplayed()
        compose.runOnIdle { state.value = state.value.copy(isSeeking = false) }
        compose.onNodeWithContentDescription(forward).assertDoesNotExist()
    }

    @Test fun compareSeekContentLayoutAcrossTenDrags() {
        val state = mutableStateOf(SeekState())
        var oldMeasures = 0
        var oldTextLayouts = 0
        var newMeasures = 0
        val oldContent = measureProbe { oldMeasures++ }
        val newContent = measureProbe { newMeasures++ }
        compose.setContent {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                RoundFiveSeekContent(state, oldContent) { oldTextLayouts++ }
                SeekIndicator(state, newContent)
            }
        }
        // Exclude initial mounting. A 42dp gesture crosses 20dp at step 15 of
        // 30, then emits distinct 8..16 second offsets before ACTION_UP.
        compose.runOnIdle { oldMeasures = 0; oldTextLayouts = 0; newMeasures = 0 }
        repeat(10) { drag ->
            val direction = if (drag % 2 == 0) -1 else 1
            val base = if (direction < 0) 59_600L else 43_600L
            for (seconds in 8..16) {
                compose.runOnIdle { state.value = SeekState(true, direction * seconds * 1_000L, base) }
            }
            compose.runOnIdle { state.value = SeekState() }
        }
        compose.waitForIdle()
        reportWorkload("seek-layout", "drags" to 10, "updates" to 90,
            "round5Measures" to oldMeasures, "round5TextLayouts" to oldTextLayouts,
            "round6Measures" to newMeasures)
        assertTrue(oldMeasures >= 10)
        assertTrue(oldTextLayouts >= 10)
        assertEquals(0, newMeasures)
    }
}

private fun measureProbe(onMeasure: () -> Unit) = Modifier.layout { measurable, constraints ->
    onMeasure()
    val child = measurable.measure(constraints)
    layout(child.width, child.height) { child.placeRelative(0, 0) }
}

// Visual subtree from ceae000, limited to this workload's sub-minute offsets.
// Probe Text itself, not its parent Box, whose constraints can stay unchanged.
@Composable
private fun RoundFiveSeekContent(state: State<SeekState>, probe: Modifier, onLayout: () -> Unit) {
    val current = state.value
    AnimatedVisibility(visible = current.isSeeking, enter = fadeIn(), exit = fadeOut()) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.Center,
            modifier = Modifier.background(Color.Black.copy(alpha = 0.6f), RoundedCornerShape(8.dp))
                .padding(horizontal = 16.dp, vertical = 8.dp),
        ) {
            val forward = current.offsetMs >= 0L
            Icon(
                painterResource(if (forward) R.drawable.ic_fast_forward else R.drawable.ic_fast_rewind),
                contentDescription = null, tint = Color.White, modifier = Modifier.size(24.dp),
            )
            Spacer(Modifier.width(8.dp))
            val seconds = abs(current.offsetMs) / 1_000
            val offset = (if (forward) "+" else "-") + seconds + stringResource(R.string.video_seek_sec)
            Text(
                formatTime(current.basePositionMs + current.offsetMs) + "  " + offset,
                modifier = probe, color = Color.White, fontSize = 16.sp, onTextLayout = { onLayout() },
            )
        }
    }
}
