package com.juziss.localmediahub.ui.screen

import android.content.Context
import android.graphics.Color
import android.graphics.Paint
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.State
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.graphics.drawable.toBitmap
import com.juziss.localmediahub.R
import com.juziss.localmediahub.ui.component.SeekState
import kotlin.math.abs

/** Anchor the preview and the release to ACTION_DOWN, even if playback advances. */
internal fun SeekState.seekTarget(durationMs: Long = Long.MAX_VALUE): Long {
    val base = basePositionMs.coerceAtLeast(0)
    val offset = offsetMs.coerceIn(-base, Long.MAX_VALUE - base)
    return (base + offset).coerceAtMost(durationMs.takeIf { it > 0 } ?: Long.MAX_VALUE)
}

internal fun SeekState.seekLabel(minute: String, second: String): String = buildString(24) {
    val total = seekTarget() / 1_000
    val minutes = (total / 60) % 60
    if (total >= 3600) {
        append(total / 3600).append(':')
        if (minutes < 10) append('0')
    }
    append(minutes).append(':')
    if (total % 60 < 10) append('0')
    append(total % 60).append(if (offsetMs < 0) "  -" else "  +")
    val delta = abs(offsetMs / 1_000)
    if (delta >= 60) append(delta / 60).append(minute)
    append(delta % 60).append(second)
}

/** Decode both vectors and prepare the text metrics before the first drag. */
private class SeekArtwork(context: Context, density: Density, sample: String) {
    val background = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = 0x99000000.toInt() }
    val text = Paint(Paint.ANTI_ALIAS_FLAG).apply {
        color = Color.WHITE
        textSize = with(density) { 16.sp.toPx() }
    }
    val iconSize = with(density) { 24.dp.roundToPx() }
    val gap = with(density) { 8.dp.toPx() }
    val padding = gap * 2f
    val forward = checkNotNull(context.getDrawable(R.drawable.ic_fast_forward)).toBitmap(iconSize, iconSize)
    val rewind = checkNotNull(context.getDrawable(R.drawable.ic_fast_rewind)).toBitmap(iconSize, iconSize)
    private val metrics = text.fontMetrics
    val baseline = -(metrics.ascent + metrics.descent) / 2f
    val height = maxOf(iconSize.toFloat(), metrics.bottom - metrics.top) + 2f * gap
    val width = 2f * padding + iconSize + gap + text.measureText(sample)
}

@Composable
internal fun SeekIndicator(state: State<SeekState>, modifier: Modifier = Modifier) {
    val context = LocalContext.current
    val density = LocalDensity.current
    val minute = stringResource(R.string.video_seek_min)
    val second = stringResource(R.string.video_seek_sec)
    val forward = stringResource(R.string.video_seek_forward)
    val rewind = stringResource(R.string.video_seek_rewind)
    val art = remember(context, density, minute, second) {
        SeekArtwork(context, density, "99:59:59  +5${minute}59$second")
    }
    val label = remember(state, minute, second) {
        derivedStateOf { state.value.takeIf { it.isSeeking }?.seekLabel(minute, second) }
    }
    // Keep this node mounted. Snapshot reads invalidate drawing and semantics,
    // without composing a Row, laying out Text or starting a fade per gesture.
    Spacer(
        modifier
            .size(with(density) { art.width.toDp() }, with(density) { art.height.toDp() })
            .semantics {
                val current = label.value
                if (current != null) {
                    val direction = if (state.value.offsetMs < 0) rewind else forward
                    contentDescription = "$direction $current"
                    liveRegion = LiveRegionMode.Polite
                }
            }
            // Keep changes to this small overlay out of the parent display list.
            .graphicsLayer()
            .drawBehind {
                val current = label.value ?: return@drawBehind
                val icon = if (state.value.offsetMs < 0) art.rewind else art.forward
                val width = 2f * art.padding + art.iconSize + art.gap + art.text.measureText(current)
                val scale = minOf(1f, size.width / width, size.height / art.height)
                val canvas = drawContext.canvas.nativeCanvas
                val saved = canvas.save()
                try {
                    canvas.translate(center.x, center.y)
                    canvas.scale(scale, scale)
                    val x = -width / 2f
                    val y = -art.height / 2f
                    canvas.drawRoundRect(x, y, -x, -y, art.gap, art.gap, art.background)
                    canvas.drawBitmap(icon, x + art.padding, -art.iconSize / 2f, null)
                    canvas.drawText(current, x + art.padding + art.iconSize + art.gap, art.baseline, art.text)
                } finally {
                    canvas.restoreToCount(saved)
                }
            },
    )
}
