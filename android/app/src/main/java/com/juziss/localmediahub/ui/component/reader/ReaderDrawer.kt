package com.juziss.localmediahub.ui.component.reader

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalDrawerSheet
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.BookChapter
import com.juziss.localmediahub.data.Bookmark

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ReaderDrawer(
    chapters: List<BookChapter>,
    currentIndex: Int,
    bookmarks: List<Bookmark>,
    isOpen: Boolean,
    onSelect: (chapter: Int, paragraph: Int?) -> Unit,
    onDelete: (Bookmark) -> Unit,
) {
    var tocTab by remember { mutableStateOf(0) }
    ModalDrawerSheet {
        PrimaryTabRow(selectedTabIndex = tocTab) {
            Tab(
                selected = tocTab == 0,
                onClick = { tocTab = 0 },
                text = { Text(stringResource(R.string.reader_tab_toc)) },
            )
            Tab(
                selected = tocTab == 1,
                onClick = { tocTab = 1 },
                text = { Text(stringResource(R.string.reader_tab_bookmarks, bookmarks.size)) },
            )
        }
        when (tocTab) {
            0 -> ReaderChapterList(
                chapters = chapters,
                currentIndex = currentIndex,
                isOpen = isOpen,
                onSelect = { index -> onSelect(index, null) },
            )
            1 -> LazyColumn {
                itemsIndexed(bookmarks) { _, bm ->
                    BookmarkRow(
                        bookmark = bm,
                        chapterTitle = chapters.getOrNull(bm.chapterIndex)?.title ?: "—",
                        onClick = { onSelect(bm.chapterIndex, bm.paragraphIndex) },
                        onDelete = { onDelete(bm) },
                    )
                }
                if (bookmarks.isEmpty()) {
                    item {
                        Text(
                            stringResource(R.string.reader_bookmarks_empty),
                            modifier = Modifier.padding(16.dp),
                            style = MaterialTheme.typography.bodyMedium,
                        )
                    }
                }
            }
        }
    }
}

/**
 * 书签列表条目。点击加载对应章节并跳转至段落；末尾图标删除书签。
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun BookmarkRow(
    bookmark: Bookmark,
    chapterTitle: String,
    onClick: () -> Unit,
    onDelete: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 8.dp)
            .combinedClickable(onClick = onClick),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(
                chapterTitle,
                style = MaterialTheme.typography.titleSmall,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                bookmark.preview,
                style = MaterialTheme.typography.bodyMedium,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                stringResource(R.string.reader_bookmark_paragraph, bookmark.paragraphIndex + 1),
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                style = MaterialTheme.typography.labelSmall,
            )
        }
        IconButton(onClick = onDelete) {
            Icon(Icons.Filled.Delete, contentDescription = stringResource(R.string.reader_delete_bookmark))
        }
    }
}
