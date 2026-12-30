package com.juziss.localmediahub.ui.component.reader

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Clear
import androidx.compose.material.icons.filled.Search
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationDrawerItem
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.BookChapter
import kotlinx.coroutines.launch

/** Numeric input is the one-based chapter number shown in the drawer. */
internal fun filterChapters(chapters: List<BookChapter>, query: String): List<BookChapter> {
    val term = query.trim()
    if (term.isEmpty()) return chapters
    val number = term.toIntOrNull()
    if (number != null) return chapters.filter { it.index + 1 == number }
    return chapters.filter {
        it.title.contains(term, ignoreCase = true) || it.volume.orEmpty().contains(term, ignoreCase = true)
    }
}

@Composable
internal fun ReaderChapterList(
    chapters: List<BookChapter>,
    currentIndex: Int,
    isOpen: Boolean,
    onSelect: (Int) -> Unit,
) {
    var query by remember { mutableStateOf("") }
    val results = remember(chapters, query) { filterChapters(chapters, query) }
    val state = rememberLazyListState()
    val scope = rememberCoroutineScope()
    val focus = LocalFocusManager.current
    val currentPosition = remember(chapters, currentIndex) {
        if (chapters.getOrNull(currentIndex)?.index == currentIndex) currentIndex
        else chapters.indexOfFirst { it.index == currentIndex }.coerceAtLeast(0)
    }

    LaunchedEffect(isOpen, query, chapters) {
        if (!isOpen) {
            focus.clearFocus()
            query = ""
        } else if (results.isNotEmpty()) {
            state.scrollToItem(if (query.isBlank()) currentPosition else 0)
        }
    }

    Column(Modifier.fillMaxWidth().imePadding()) {
        OutlinedTextField(
            value = query,
            onValueChange = { query = it },
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
            singleLine = true,
            placeholder = {
                Text(stringResource(R.string.reader_find_chapter), maxLines = 1, overflow = TextOverflow.Ellipsis)
            },
            leadingIcon = { Icon(Icons.Filled.Search, contentDescription = null) },
            trailingIcon = if (query.isEmpty()) null else {
                {
                    IconButton(onClick = { query = "" }) {
                        Icon(Icons.Filled.Clear, contentDescription = stringResource(R.string.browse_search_clear))
                    }
                }
            },
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(onDone = { focus.clearFocus() }),
        )
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = stringResource(
                    if (query.isBlank()) R.string.reader_chapters_count else R.string.reader_chapters_matched,
                    results.size,
                ),
                modifier = Modifier.weight(1f),
                style = MaterialTheme.typography.labelLarge,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            TextButton(
                enabled = chapters.isNotEmpty(),
                onClick = {
                    focus.clearFocus()
                    if (query.isNotEmpty()) query = ""
                    else scope.launch { state.scrollToItem(currentPosition) }
                },
            ) { Text(stringResource(R.string.reader_current_chapter)) }
        }
        LazyColumn(state = state, modifier = Modifier.weight(1f)) {
            if (results.isEmpty()) {
                item {
                    Text(
                        stringResource(R.string.reader_chapters_empty),
                        modifier = Modifier.padding(16.dp),
                        style = MaterialTheme.typography.bodyMedium,
                    )
                }
            }
            items(results, key = { it.index }) { chapter ->
                NavigationDrawerItem(
                    modifier = Modifier.padding(horizontal = 8.dp),
                    selected = chapter.index == currentIndex,
                    onClick = {
                        focus.clearFocus()
                        onSelect(chapter.index)
                    },
                    icon = {
                        Text((chapter.index + 1).toString(), style = MaterialTheme.typography.labelMedium)
                    },
                    label = {
                        Column {
                            if (!chapter.volume.isNullOrBlank()) {
                                Text(
                                    chapter.volume,
                                    style = MaterialTheme.typography.labelSmall,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            Text(chapter.title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    },
                )
            }
        }
    }
}
