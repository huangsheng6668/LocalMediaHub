package com.juziss.localmediahub.ui.component.reader

import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import kotlin.math.abs

/**
 * The live list follows the finger. Only a committed release may load a new
 * chapter or change saved progress, even if the network is slower than a drag.
 */
@Composable
internal fun Modifier.readerPageDrag(
    enabled: Boolean,
    chapterIndex: Int,
    onCommit: (PageTurnDirection, Float) -> Unit,
): Modifier {
    if (!enabled) return this
    val commit by rememberUpdatedState(onCommit)
    var offset by remember(chapterIndex) { mutableFloatStateOf(0f) }
    return pointerInput(chapterIndex) {
        detectHorizontalDragGestures(
            onDragStart = { offset = 0f },
            onHorizontalDrag = { _, delta -> offset += delta },
            onDragCancel = { offset = 0f },
            onDragEnd = {
                val ratio = (offset / size.width.coerceAtLeast(1)).coerceIn(-1f, 1f)
                offset = 0f
                if (resolveDragOutcome(ratio) == DragOutcome.COMMIT) {
                    commit(if (ratio < 0) PageTurnDirection.NEXT else PageTurnDirection.PREV, abs(ratio))
                }
            },
        )
    }.graphicsLayer { translationX = offset }
}
