package com.juziss.localmediahub.ui.screen

import android.graphics.Color
import android.graphics.Paint
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.juziss.localmediahub.R
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest

/** Reserve the badge once. Only a visible spinner requests another draw. */
@Composable
internal fun BufferingBadge(buffering: State<Boolean>, reconnecting: State<Boolean>, modifier: Modifier = Modifier) {
    var visible by remember(buffering) { mutableStateOf(false) }
    var angle by remember { mutableIntStateOf(0) }
    LaunchedEffect(buffering) {
        snapshotFlow { buffering.value }.collectLatest { stalled ->
            visible = false
            if (!stalled) return@collectLatest
            delay(300)
            visible = true
            while (true) {
                delay(100)
                angle = (angle + 36) % 360
            }
        }
    }

    val normal = stringResource(R.string.player_buffering)
    val retry = stringResource(R.string.player_reconnecting)
    val density = LocalDensity.current
    val text = remember(density) {
        Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = Color.WHITE
            textSize = with(density) { 16.sp.toPx() }
        }
    }
    val ring = remember(density) {
        Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = Color.WHITE
            style = Paint.Style.STROKE
            strokeWidth = with(density) { 2.dp.toPx() }
            strokeCap = Paint.Cap.ROUND
        }
    }
    val background = remember { Paint(Paint.ANTI_ALIAS_FLAG).apply { color = 0xB3000000.toInt() } }
    val radius = with(density) { 11.dp.toPx() }
    val padding = with(density) { 16.dp.toPx() }
    val textStart = padding + with(density) { 34.dp.toPx() }
    val normalWidth = textStart + text.measureText(normal) + padding
    val retryWidth = textStart + text.measureText(retry) + padding
    val metrics = text.fontMetrics
    val height = maxOf(with(density) { 24.dp.toPx() }, metrics.bottom - metrics.top) + with(density) { 24.dp.toPx() }
    val baseline = (height - metrics.ascent - metrics.descent) / 2f
    Spacer(
        modifier
            .size(with(density) { maxOf(normalWidth, retryWidth).toDp() }, with(density) { height.toDp() })
            .semantics {
                if (visible) {
                    liveRegion = LiveRegionMode.Polite
                    progressBarRangeInfo = ProgressBarRangeInfo.Indeterminate
                    contentDescription = if (reconnecting.value) retry else normal
                }
            }
            // Keep changes to this small overlay out of the parent display list.
            .graphicsLayer()
            .drawBehind {
                if (!visible) return@drawBehind
                val offline = reconnecting.value
                val width = if (offline) retryWidth else normalWidth
                val scale = minOf(1f, size.width / width, size.height / height)
                val canvas = drawContext.canvas.nativeCanvas
                val saved = canvas.save()
                try {
                    canvas.translate(center.x - width * scale / 2f, center.y - height * scale / 2f)
                    canvas.scale(scale, scale)
                    canvas.drawRoundRect(0f, 0f, width, height, padding, padding, background)
                    canvas.drawArc(padding, height / 2f - radius, padding + 2 * radius, height / 2f + radius,
                        angle - 90f, 250f, false, ring)
                    canvas.drawText(if (offline) retry else normal, textStart, baseline, text)
                } finally {
                    canvas.restoreToCount(saved)
                }
            },
    )
}
