package com.juziss.localmediahub.ui.component

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.collectLatest

/** Tap or drag the full track to seek. Scroll pixels only invalidate drawing. */
@Composable
fun VerticalScrollbar(
    listState: LazyListState,
    itemCount: Int,
    modifier: Modifier = Modifier,
    onDragStateChanged: (Boolean) -> Unit = {},
) {
    if (itemCount <= 0) return
    var dragging by remember(listState, itemCount) { mutableStateOf(false) }
    var progress by remember(listState, itemCount) { mutableFloatStateOf(0f) }
    var target by remember(listState, itemCount) { mutableStateOf<Int?>(null) }
    val onDrag by rememberUpdatedState(onDragStateChanged)

    LaunchedEffect(dragging) { onDrag(dragging) }
    LaunchedEffect(listState, itemCount) {
        snapshotFlow { target }.collectLatest { index ->
            if (index != null) {
                listState.scrollToItem(index)
                if (target == index) target = null
            }
        }
    }

    Box(
        modifier = modifier
            .width(28.dp)
            .padding(vertical = 48.dp)
            .pointerInput(listState, itemCount) {
                awaitEachGesture {
                    val down = awaitFirstDown()
                    if (size.height <= 0 || itemCount <= 1) return@awaitEachGesture
                    dragging = true
                    try {
                        var pointer = down
                        while (pointer.pressed) {
                            progress = (pointer.position.y / size.height).coerceIn(0f, 1f)
                            target = (progress * (itemCount - 1)).toInt()
                            pointer.consume()
                            pointer = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: break
                        }
                    } finally {
                        dragging = false
                    }
                }
            }
            .drawBehind {
                if (size.height <= 0 || size.width <= 0) return@drawBehind
                val info = listState.layoutInfo
                val visible = info.visibleItemsInfo
                val ratio = (visible.size.toFloat() / itemCount).coerceIn(0.05f, 1f)
                val thumbHeight = (size.height * ratio).coerceIn(minOf(32.dp.toPx(), size.height), size.height)
                val position = if (dragging) progress else {
                    val itemHeight = visible.firstOrNull()?.size?.coerceAtLeast(1) ?: 1
                    val fraction = listState.firstVisibleItemScrollOffset.toFloat() / itemHeight
                    ((listState.firstVisibleItemIndex + fraction) / (itemCount - 1).coerceAtLeast(1))
                        .coerceIn(0f, 1f)
                }
                val track = minOf(4.dp.toPx(), size.width)
                val thumb = minOf((if (dragging) 10.dp else 6.dp).toPx(), size.width)
                drawRoundRect(
                    Color.White.copy(alpha = 0.15f), Offset((size.width - track) / 2f, 0f),
                    Size(track, size.height), CornerRadius(2.dp.toPx()),
                )
                drawRoundRect(
                    Color.White.copy(alpha = if (dragging) 0.85f else 0.5f),
                    Offset((size.width - thumb) / 2f, (size.height - thumbHeight) * position),
                    Size(thumb, thumbHeight), CornerRadius(3.dp.toPx()),
                )
            },
    )
}
