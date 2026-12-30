package com.juziss.localmediahub.ui.component.reader

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Favorite
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.LocalTextStyle
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextIndent
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import coil3.compose.AsyncImage
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.Block
import com.juziss.localmediahub.data.ReaderSettings
import com.juziss.localmediahub.data.ReadingMode
import com.juziss.localmediahub.data.ScrollModeChapter

/**
 * 分章、滚动和翻页快照共用 ReaderListLayout 约定的标题、正文和结束标记。
 * 快照用独立列表状态，仅读取旧视口附近的块，不持有阅读会话或触发书签操作。
 */
@Composable
internal fun ReaderChapterContent(
    chapters: List<ScrollModeChapter>,
    settings: ReaderSettings,
    contentDp: Dp,
    listState: LazyListState,
    onBookmark: (block: Int, chapter: Int) -> Unit,
    onTurn: (PageTurnDirection) -> Unit,
    onToggleChrome: () -> Unit,
    modifier: Modifier = Modifier,
    loadingMore: Boolean = false,
    snapshot: Boolean = false,
) {
    val chapterMode = settings.readingMode == ReadingMode.CHAPTER
    LazyColumn(
        state = listState,
        modifier = modifier.width(contentDp).then(
            if (snapshot) Modifier.background(MaterialTheme.colorScheme.background).clearAndSetSemantics { }
            else Modifier,
        ),
        userScrollEnabled = !snapshot,
        contentPadding = PaddingValues(vertical = 16.dp),
    ) {
        chapters.forEach { chapter ->
            val idx = chapter.chapterIndex
            item(key = "title_$idx", contentType = "title") {
                Text(
                    text = chapter.title,
                    style = MaterialTheme.typography.titleMedium.copy(
                        fontWeight = FontWeight.Normal,
                        fontSize = (settings.fontSizeSp + 6).sp,
                        fontFamily = FontFamily.Serif,
                        textAlign = TextAlign.Center,
                    ),
                    color = MaterialTheme.colorScheme.onBackground,
                    modifier = Modifier.fillMaxWidth().padding(top = 32.dp, bottom = 24.dp),
                )
            }
            // Compose builds keys outside the viewport too. Key by index
            // without reading a paragraph for each entry in that lookup table.
            items(
                count = chapter.blocks.size,
                key = { blockIdx -> "block_${idx}_$blockIdx" },
                contentType = { blockIdx -> chapter.blocks[blockIdx].type },
            ) { blockIdx ->
                BlockItem(
                    block = chapter.blocks[blockIdx],
                    settings = settings,
                    snapshot = snapshot,
                    onBookmark = { onBookmark(blockIdx, idx) },
                    onTurn = onTurn,
                    onToggleChrome = onToggleChrome,
                )
            }
            item(key = "sep_$idx", contentType = "separator") {
                Text(
                    text = if (chapterMode) "❖" else "— — —",
                    style = if (chapterMode) MaterialTheme.typography.titleMedium else MaterialTheme.typography.labelMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.fillMaxWidth().padding(vertical = 24.dp).then(
                        if (chapterMode && !snapshot) Modifier.clickable { onTurn(PageTurnDirection.NEXT) }
                        else Modifier,
                    ),
                )
            }
        }
        if (loadingMore) {
            item(key = "loading_more") {
                Box(Modifier.fillMaxWidth().padding(16.dp), contentAlignment = Alignment.Center) {
                    CircularProgressIndicator(modifier = Modifier.size(24.dp))
                }
            }
        }
    }
}

@Composable
private fun BlockItem(
    block: Block,
    settings: ReaderSettings,
    snapshot: Boolean,
    onBookmark: () -> Unit,
    onTurn: (PageTurnDirection) -> Unit,
    onToggleChrome: () -> Unit,
) {
    val context = LocalContext.current
    when (block.type) {
        "text" -> ParagraphItem(
            text = block.value ?: "",
            fontSizeSp = settings.fontSizeSp.sp,
            lineHeightSp = (settings.fontSizeSp * settings.lineHeightMultiplier).sp,
            letterSpacingSp = (settings.fontSizeSp * settings.letterSpacing).sp,
            fontFamily = settings.fontFamily.toFontFamily(),
            firstLineIndent = settings.firstLineIndent,
            paragraphGapEm = if (settings.paragraphSpacing) 1.6f else 1.2f,
            readingMode = settings.readingMode,
            snapshot = snapshot,
            onAddBookmark = onBookmark,
            onCopy = {
                val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                cm.setPrimaryClip(ClipData.newPlainText("paragraph", block.value ?: ""))
            },
            onTurn = onTurn,
            onToggleChrome = onToggleChrome,
        )
        "image" -> {
            if (block.src.isNullOrEmpty()) {
                Text(
                    text = "[本图片无法显示]",
                    modifier = Modifier.fillMaxWidth().padding(vertical = 16.dp),
                    style = MaterialTheme.typography.bodyMedium.copy(
                        fontStyle = androidx.compose.ui.text.font.FontStyle.Italic,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    ),
                )
            } else {
                // Auth headers 由 OkHttpClient（AuthInterceptor）自动注入
                AsyncImage(
                    model = block.src,
                    contentDescription = null,
                    modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp),
                )
            }
        }
    }
}

/**
 * 一段文字，长按弹出"添加书签 / 复制段落"菜单。
 * 分章模式下点击左/右区域（占屏幕宽度 20%）触发翻章；其余区域或滚动模式下触发 chrome 切换。
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun ParagraphItem(
    text: String,
    fontSizeSp: TextUnit,
    lineHeightSp: TextUnit,
    letterSpacingSp: TextUnit = 0.sp,
    fontFamily: FontFamily,
    firstLineIndent: Boolean,
    paragraphGapEm: Float,  // 1.2f or 1.6f
    readingMode: ReadingMode = ReadingMode.CHAPTER,
    onAddBookmark: () -> Unit,
    onCopy: () -> Unit,
    onTurn: (PageTurnDirection) -> Unit = {},
    onToggleChrome: () -> Unit = {},
    snapshot: Boolean = false,
) {
    var showMenu by remember { mutableStateOf(false) }
    val turn by rememberUpdatedState(onTurn)
    val toggle by rememberUpdatedState(onToggleChrome)
    Column {
        Text(
            text = text,
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = (paragraphGapEm * 4).dp)
                .pointerInput(readingMode, snapshot) {
                    if (snapshot) return@pointerInput
                    detectTapGestures(
                        onTap = { offset ->
                            val ratio = offset.x / size.width.coerceAtLeast(1)
                            when {
                                readingMode == ReadingMode.SCROLL -> toggle()
                                ratio < 0.20f -> turn(PageTurnDirection.PREV)
                                ratio > 0.80f -> turn(PageTurnDirection.NEXT)
                                else -> toggle()
                            }
                        },
                        onLongPress = { showMenu = true },
                    )
                },
            style = LocalTextStyle.current.copy(
                fontSize = fontSizeSp,
                lineHeight = lineHeightSp,
                fontFamily = fontFamily,
                letterSpacing = letterSpacingSp,
                textIndent = if (firstLineIndent) TextIndent(firstLine = 2.em) else TextIndent.None,
            ),
        )
        if (showMenu) DropdownMenu(expanded = true, onDismissRequest = { showMenu = false }) {
            DropdownMenuItem(
                text = { Text(stringResource(R.string.reader_add_bookmark)) },
                onClick = { onAddBookmark(); showMenu = false },
                leadingIcon = { Icon(Icons.Filled.Favorite, contentDescription = null) },
            )
            DropdownMenuItem(
                text = { Text(stringResource(R.string.reader_copy_paragraph)) },
                onClick = { onCopy(); showMenu = false },
            )
        }
    }
}
