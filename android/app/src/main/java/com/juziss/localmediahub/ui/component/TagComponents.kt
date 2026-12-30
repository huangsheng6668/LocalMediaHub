package com.juziss.localmediahub.ui.component

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.res.stringResource
import com.juziss.localmediahub.R
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.Tag

@Composable
internal fun TagFilterBar(
    tags: List<Tag>,
    activeTagFilter: Tag?,
    onTagClick: (Tag) -> Unit,
) {
    // Large tag libraries must leave room for the result grid, even in landscape.
    LazyRow(
        contentPadding = PaddingValues(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        item {
            Text(
                text = stringResource(R.string.tag_title),
                style = MaterialTheme.typography.labelLarge,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        items(tags, key = { it.id }) { tag ->
            val color = parseColorHex(tag.color)
            FilterChip(
                selected = activeTagFilter?.id == tag.id,
                onClick = { onTagClick(tag) },
                label = {
                    Text(
                        text = tag.name,
                        modifier = Modifier.widthIn(max = 180.dp),
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                },
                leadingIcon = { Canvas(Modifier.size(10.dp)) { drawCircle(color = color) } },
                colors = FilterChipDefaults.filterChipColors(selectedContainerColor = color.copy(alpha = 0.2f)),
            )
        }
    }
}

@Composable
internal fun TagMenuDialog(
    file: MediaFile,
    tags: List<Tag>,
    fileTags: List<Tag>,
    onTagFile: (tagId: String) -> Unit,
    onUntagFile: (tagId: String) -> Unit,
    onDismiss: () -> Unit,
) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = {
            Text(
                text = stringResource(R.string.tag_list_title, file.name),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        },
        text = {
            if (tags.isEmpty()) {
                Text(stringResource(R.string.tag_empty))
            } else {
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    tags.forEach { tag ->
                        val isApplied = fileTags.any { it.id == tag.id }
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable {
                                    if (isApplied) onUntagFile(tag.id) else onTagFile(tag.id)
                                }
                                .padding(vertical = 4.dp),
                        ) {
                            Checkbox(
                                checked = isApplied,
                                onCheckedChange = { checked ->
                                    if (checked) onTagFile(tag.id) else onUntagFile(tag.id)
                                },
                            )
                            Spacer(modifier = Modifier.width(8.dp))
                            Box(
                                modifier = Modifier
                                    .size(14.dp)
                            ) {
                                Canvas(
                                    modifier = Modifier.fillMaxSize()
                                ) {
                                    drawCircle(color = parseColorHex(tag.color))
                                }
                            }
                            Spacer(modifier = Modifier.width(8.dp))
                            Text(tag.name)
                        }
                    }
                }
            }
        },
        confirmButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(R.string.done))
            }
        },
    )
}

internal fun parseColorHex(hex: String): Color {
    return try {
        val cleaned = hex.removePrefix("#")
        val argb = when (cleaned.length) {
            6 -> "FF$cleaned"
            8 -> cleaned
            else -> return Color.Gray
        }
        Color(argb.toLong(16))
    } catch (_: Exception) {
        Color.Gray
    }
}
