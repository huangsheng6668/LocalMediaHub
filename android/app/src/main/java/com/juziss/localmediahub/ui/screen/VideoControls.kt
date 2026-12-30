package com.juziss.localmediahub.ui.screen

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.media3.common.PlaybackException
import androidx.media3.datasource.HttpDataSource
import com.juziss.localmediahub.R
import com.juziss.localmediahub.util.formatTime

@Composable
internal fun VideoHeader(
    title: String,
    local: Boolean,
    transcoding: Boolean,
    onBack: () -> Unit,
    onPip: () -> Unit,
    onSelectSource: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier = modifier.fillMaxWidth()
            .background(Brush.verticalGradient(listOf(Color.Black.copy(alpha = 0.85f), Color.Transparent)))
            .statusBarsPadding().displayCutoutPadding().padding(start = 4.dp, end = 8.dp, bottom = 22.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(onClick = onBack) {
            Icon(Icons.AutoMirrored.Filled.ArrowBack, stringResource(R.string.back), tint = Color.White)
        }
        Text(
            title, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis,
            style = MaterialTheme.typography.titleMedium, color = Color.White,
        )
        if (local) {
            Text(stringResource(R.string.player_offline), style = MaterialTheme.typography.labelMedium, color = Color.White)
        } else {
            var expanded by remember { mutableStateOf(false) }
            val selection = stringResource(R.string.player_select_source)
            Box {
                TextButton(
                    onClick = { expanded = true },
                    modifier = Modifier.semantics { contentDescription = selection },
                ) {
                    Text(stringResource(if (transcoding) R.string.player_hls else R.string.player_original), color = Color.White)
                    Icon(Icons.Default.ArrowDropDown, null, tint = Color.White)
                }
                DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }) {
                    for (useHls in listOf(false, true)) {
                        DropdownMenuItem(
                            text = { Text(stringResource(if (useHls) R.string.player_hls else R.string.player_original)) },
                            enabled = useHls != transcoding,
                            onClick = {
                                expanded = false
                                onSelectSource(useHls)
                            },
                        )
                    }
                }
            }
        }
        IconButton(onClick = onPip) {
            Icon(painterResource(R.drawable.ic_player_pip), stringResource(R.string.pip_button), tint = Color.White)
        }
    }
}

@Composable
internal fun VideoFailurePanel(
    message: String,
    positionMs: Long,
    onRetry: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    Column(
        modifier = modifier.padding(horizontal = 24.dp)
            .background(Color.Black.copy(alpha = 0.82f), RoundedCornerShape(16.dp))
            .padding(horizontal = 18.dp, vertical = 12.dp)
            .semantics { liveRegion = LiveRegionMode.Polite },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(message, color = Color.White, textAlign = TextAlign.Center)
        if (onRetry != null) {
            Button(
                onClick = onRetry,
                colors = ButtonDefaults.buttonColors(containerColor = Color.White, contentColor = Color.Black),
            ) {
                Text(
                    if (positionMs > 0) stringResource(R.string.player_retry_position, formatTime(positionMs))
                    else stringResource(R.string.retry),
                )
            }
        }
    }
}

internal fun playbackFailureReason(error: PlaybackException, local: Boolean, transcoding: Boolean): Int {
    val status = generateSequence<Throwable>(error) { it.cause }
        .filterIsInstance<HttpDataSource.InvalidResponseCodeException>().firstOrNull()?.responseCode
    return when {
        status == 401 || status == 403 -> R.string.player_auth_error
        error.errorCode == PlaybackException.ERROR_CODE_IO_FILE_NOT_FOUND ||
            (status == 404 && !transcoding) -> R.string.player_missing_file
        !local && (status != null ||
            error.errorCode == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED ||
            error.errorCode == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT) -> R.string.player_network_error
        else -> R.string.player_source_error
    }
}
