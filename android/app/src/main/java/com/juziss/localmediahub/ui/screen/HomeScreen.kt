package com.juziss.localmediahub.ui.screen

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.windowsizeclass.ExperimentalMaterial3WindowSizeClassApi
import androidx.compose.material3.windowsizeclass.WindowWidthSizeClass
import androidx.compose.material3.windowsizeclass.calculateWindowSizeClass
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.viewmodel.compose.viewModel
import com.juziss.localmediahub.R
import com.juziss.localmediahub.TextReaderActivity
import com.juziss.localmediahub.data.DownloadEntry
import com.juziss.localmediahub.data.LastBrowseLocation
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.data.PlaybackProgressEntry
import com.juziss.localmediahub.data.RecentMediaEntry
import com.juziss.localmediahub.data.Tag
import com.juziss.localmediahub.ui.component.BleChannelSection
import com.juziss.localmediahub.ui.component.bleSettingsViewModelOrNull
import com.juziss.localmediahub.ui.component.home.BookshelfCard
import com.juziss.localmediahub.ui.component.home.CollectionChip
import com.juziss.localmediahub.ui.component.home.ContinueWatchingCard
import com.juziss.localmediahub.ui.component.home.DownloadedPreviewCard
import com.juziss.localmediahub.ui.component.home.EmptyHomeStateCard
import com.juziss.localmediahub.ui.component.home.FavoritePreviewCard
import com.juziss.localmediahub.ui.component.home.HeroCard
import com.juziss.localmediahub.ui.component.home.LibraryCard
import com.juziss.localmediahub.ui.component.home.RecentMediaCard
import com.juziss.localmediahub.ui.component.home.SectionHeader
import com.juziss.localmediahub.viewmodel.HomeViewModel
import com.juziss.localmediahub.viewmodel.LibrarySummary

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class, ExperimentalMaterial3WindowSizeClassApi::class)
@Composable
fun HomeScreen(
    onOpenLibrary: (LibrarySummary) -> Unit,
    onResumeBrowse: (LastBrowseLocation) -> Unit,
    onOpenFavorites: () -> Unit,
    onOpenCollection: (Tag) -> Unit,
    onContinueWatching: (PlaybackProgressEntry) -> Unit,
    onOpenRecentMedia: (RecentMediaEntry) -> Unit,
    onFavoriteClick: (MediaFile) -> Unit = {},
    onDisconnect: () -> Unit = {},
    onOpenBookshelf: () -> Unit = {},
    downloadedEntries: List<DownloadEntry> = emptyList(),
    onOpenDownloads: () -> Unit = {},
    onDownloadClick: (DownloadEntry) -> Unit = {},
    viewModel: HomeViewModel = viewModel(),
) {
    val uiState by viewModel.uiState.collectAsState()
    val recentBooks by viewModel.recentBooks.collectAsState()
    val context = LocalContext.current

    // Start BLE auto-reconnect even when its settings are below the fold.
    val bleSettings = bleSettingsViewModelOrNull()
    val activity = context as? android.app.Activity
    val windowClass = activity?.let { calculateWindowSizeClass(it) }
    val horizontalPadding = when (windowClass?.widthSizeClass) {
        WindowWidthSizeClass.Expanded -> 32.dp
        WindowWidthSizeClass.Medium -> 24.dp
        else -> 16.dp
    }

    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        topBar = {
            TopAppBar(
                title = {
                    Text(
                        text = stringResource(R.string.app_name),
                        fontWeight = FontWeight.Bold,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                },
                actions = {
                    IconButton(
                        onClick = viewModel::refresh,
                        enabled = !uiState.isLoading && uiState.serverLabel.isNotBlank(),
                    ) {
                        Icon(Icons.Filled.Refresh, contentDescription = stringResource(R.string.refresh))
                    }
                    IconButton(onClick = onDisconnect) {
                        Icon(
                            Icons.Filled.Close,
                            contentDescription = stringResource(R.string.home_disconnect),
                            tint = MaterialTheme.colorScheme.error,
                        )
                    }
                },
                colors = TopAppBarDefaults.topAppBarColors(
                    containerColor = MaterialTheme.colorScheme.background,
                    titleContentColor = MaterialTheme.colorScheme.onBackground,
                ),
            )
        }
    ) { innerPadding ->
        LazyColumn(
            modifier = Modifier
                .fillMaxSize()
                .background(MaterialTheme.colorScheme.background)
                .padding(innerPadding),
            contentPadding = PaddingValues(start = horizontalPadding, end = horizontalPadding, top = 12.dp, bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            item(key = "overview") {
                HeroCard(
                    uiState = uiState,
                    onResumeBrowse = onResumeBrowse,
                    onOpenFavorites = onOpenFavorites,
                    downloadCount = downloadedEntries.size,
                    onOpenDownloads = onOpenDownloads,
                    onRetry = viewModel::refresh,
                    onOpenWeb = {
                        try {
                            val url = uiState.serverLabel
                            if (url.isNotEmpty()) {
                                val intent = android.content.Intent(android.content.Intent.ACTION_VIEW, android.net.Uri.parse(url))
                                context.startActivity(intent)
                            }
                        } catch (_: Exception) {}
                    }
                )
            }
 
            if (uiState.showEmptyLibrary) {
                item {
                    EmptyHomeStateCard()
                }
            }
 
            if (uiState.libraries.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_libraries),
                        subtitle = if (uiState.libraryError != null) {
                            stringResource(R.string.home_previous_result)
                        } else {
                            stringResource(R.string.home_section_libraries_desc, uiState.libraries.size)
                        },
                    )
                }
                item {
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(14.dp),
                    ) {
                        items(uiState.libraries, key = { it.path }) { library ->
                            LibraryCard(library = library, onClick = { onOpenLibrary(library) })
                        }
                    }
                }
            }
 
            if (uiState.collections.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_collections),
                        subtitle = stringResource(
                            if (uiState.collectionError != null) R.string.home_previous_result
                            else R.string.home_section_collections_desc
                        ),
                    )
                }
                item {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        uiState.collections.take(8).forEach { collection ->
                            CollectionChip(
                                collection = collection,
                                onClick = { onOpenCollection(collection.tag) },
                            )
                        }
                    }
                }
            }
 
            if (uiState.continueWatching.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_continue),
                        subtitle = stringResource(R.string.home_section_continue_desc),
                    )
                }
                item {
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(14.dp),
                    ) {
                        items(uiState.continueWatching, key = { "${it.file.relativePath}-${it.updatedAt}" }) { entry ->
                            ContinueWatchingCard(
                                entry = entry,
                                onClick = { onContinueWatching(entry) },
                            )
                        }
                    }
                }
            }

            if (recentBooks.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_bookshelf),
                        subtitle = stringResource(R.string.home_section_bookshelf_desc),
                        action = {
                            TextButton(onClick = onOpenBookshelf) {
                                Text(stringResource(R.string.bookshelf_view_all))
                            }
                        },
                    )
                }
                item {
                    BookshelfCard(
                        books = recentBooks,
                        onOpen = { entry ->
                            context.startActivity(
                                TextReaderActivity.newIntent(context, entry.path)
                            )
                        },
                    )
                }
            }
 
            if (uiState.recentMedia.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_recent),
                        subtitle = stringResource(R.string.home_section_recent_desc),
                    )
                }
                item {
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(14.dp),
                    ) {
                        items(uiState.recentMedia, key = { "${it.file.relativePath}-${it.openedAt}" }) { entry ->
                            RecentMediaCard(
                                entry = entry,
                                getThumbnailUrl = viewModel::getThumbnailUrl,
                                onClick = { onOpenRecentMedia(entry) },
                            )
                        }
                    }
                }
            }
 
            if (uiState.favoriteFiles.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_favorites),
                        subtitle = stringResource(R.string.home_section_favorites_desc),
                    )
                }
                item {
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(14.dp),
                    ) {
                        items(uiState.favoriteFiles, key = { it.relativePath }) { file ->
                            FavoritePreviewCard(
                                file = file,
                                onClick = { onFavoriteClick(file) },
                            )
                        }
                    }
                }
            }
 
            if (downloadedEntries.isNotEmpty()) {
                item {
                    SectionHeader(
                        title = stringResource(R.string.home_section_downloads),
                        subtitle = stringResource(R.string.home_section_downloads_desc),
                    )
                }
                item {
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(14.dp),
                    ) {
                        items(downloadedEntries.take(10), key = { "home-download-${it.file.relativePath}" }) { entry ->
                            DownloadedPreviewCard(
                                entry = entry,
                                onClick = { onDownloadClick(entry) },
                            )
                        }
                    }
                }
            }
 
            if (bleSettings != null) {
                item(key = "ble") { BleChannelSection(bleSettings) }
            }
        }
    }
}
