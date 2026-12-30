package com.juziss.localmediahub.ui.component.reader

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Menu
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material3.BottomAppBar
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.juziss.localmediahub.R

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ReaderTopBar(
    chromeVisible: Boolean,
    title: String,
    isAutoScrolling: Boolean,
    onBack: () -> Unit,
    onSettings: () -> Unit,
    onAutoScroll: () -> Unit,
    onDrawer: () -> Unit,
) {
    AnimatedVisibility(visible = chromeVisible, enter = fadeIn(), exit = fadeOut()) {
        TopAppBar(
            // Ink Editorial：幽灵 chrome —— 栏色 = 阅读底色，无阴影。
            colors = TopAppBarDefaults.topAppBarColors(
                containerColor = MaterialTheme.colorScheme.background,
            ),
            title = {
                Text(
                    title,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            },
            navigationIcon = {
                IconButton(onClick = onBack) {
                    Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = stringResource(R.string.reader_back))
                }
            },
            actions = {
                IconButton(onClick = onSettings) {
                    Text(stringResource(R.string.reader_font_size))
                }
                IconButton(onClick = onAutoScroll) {
                    if (isAutoScrolling) {
                        Text("‖")
                    } else {
                        Icon(Icons.Filled.PlayArrow, contentDescription = stringResource(R.string.reader_autoscroll))
                    }
                }
                IconButton(onClick = onDrawer) {
                    Icon(Icons.Filled.Menu, contentDescription = stringResource(R.string.reader_tab_toc))
                }
            },
        )
    }
}

@Composable
internal fun ReaderBottomBar(
    chromeVisible: Boolean,
    isScrollMode: Boolean,
    percent: Int,
    idx: Int,
    totalChaptersCount: Int,
    isLoading: Boolean,
    autoScrollSpeed: Int?,
    onTurn: (PageTurnDirection) -> Unit,
) {
    AnimatedVisibility(visible = chromeVisible, enter = fadeIn(), exit = fadeOut()) {
        Column {
            LinearProgressIndicator(
                progress = { percent / 100f },
                modifier = Modifier.fillMaxWidth().height(3.dp),
                color = MaterialTheme.colorScheme.secondary,
            )
            BottomAppBar(
                containerColor = MaterialTheme.colorScheme.background,
            ) {
                if (isScrollMode) {
                    Text(
                        stringResource(
                            R.string.reader_progress_scroll,
                            percent,
                            idx + 1,
                            totalChaptersCount,
                        ) + if (autoScrollSpeed != null) stringResource(R.string.reader_speed_suffix, autoScrollSpeed) else "",
                        modifier = Modifier.padding(16.dp),
                    )
                } else {
                    Text(
                        stringResource(
                            R.string.reader_progress_chapter,
                            idx + 1,
                            totalChaptersCount,
                            percent,
                        ) + if (autoScrollSpeed != null) stringResource(R.string.reader_speed_suffix, autoScrollSpeed) else "",
                        modifier = Modifier.weight(1f).padding(horizontal = 8.dp),
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.bodyMedium,
                    )
                    TextButton(
                        enabled = !isLoading && idx > 0,
                        onClick = { onTurn(PageTurnDirection.PREV) },
                    ) { Text(stringResource(R.string.reader_prev_chapter)) }
                    // Ink Editorial：下一章 = 墨黑胶囊主操作（primary）。
                    Button(
                        enabled = !isLoading && idx < totalChaptersCount - 1,
                        onClick = { onTurn(PageTurnDirection.NEXT) },
                        shape = RoundedCornerShape(50),
                    ) { Text(stringResource(R.string.reader_next_chapter)) }
                }
            }
        }
    }
}
