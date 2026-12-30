package com.juziss.localmediahub.ui.screen

import com.juziss.localmediahub.ui.component.browse.DeleteConfirmDialog
import com.juziss.localmediahub.ui.component.browse.DeleteLoadingDialog
import com.juziss.localmediahub.ui.component.browse.QuickActionsDialog
 
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.foundation.layout.imePadding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.IconButton
import androidx.compose.material3.Icon
import androidx.compose.material3.TextButton
import androidx.compose.material3.BottomAppBar
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.Button
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ButtonDefaults
import androidx.compose.foundation.BorderStroke
import androidx.compose.ui.unit.dp
import androidx.compose.ui.Alignment
import androidx.compose.ui.platform.LocalContext
import android.widget.Toast
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.viewmodel.compose.viewModel
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.ui.component.TagMenuDialog
import com.juziss.localmediahub.viewmodel.BrowseState
import androidx.compose.ui.res.stringResource
import com.juziss.localmediahub.R
import com.juziss.localmediahub.viewmodel.BrowseViewModel
import com.juziss.localmediahub.ui.component.browse.BrowseFilterChipsRow
import com.juziss.localmediahub.ui.component.browse.BrowseSearchView
import com.juziss.localmediahub.ui.component.browse.BrowseContentState
import com.juziss.localmediahub.ui.component.browse.BrowseStateContent
import com.juziss.localmediahub.ui.component.browse.BrowseTopBar
import com.juziss.localmediahub.viewmodel.SearchState
import com.juziss.localmediahub.viewmodel.visibleBrowseItems
import kotlinx.coroutines.launch
 
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BrowseScreen(
    onExitBrowse: () -> Unit,
    onVideoClick: (MediaFile) -> Unit,
    onImageClick: (MediaFile, List<MediaFile>) -> Unit,
    onTextClick: (MediaFile) -> Unit,
    onFavoriteVideoClick: (MediaFile, Boolean) -> Unit = { _, _ -> },
    onFavoriteImageClick: (MediaFile, List<MediaFile>, Boolean) -> Unit = { _, _, _ -> },
    onFavoriteTextClick: (MediaFile, Boolean) -> Unit = { file, _ -> onTextClick(file) },
    viewModel: BrowseViewModel = viewModel(),
) {
    val browseState by viewModel.browseState.collectAsState()
    val currentPath by viewModel.currentPath.collectAsState()
    // Task 5: BLE degraded flag — drives the video-disabled UX (greyed cards +
    // Snackbar on click) and is read by the Coil placeholder interceptor via
    // the process-wide BleDegradedState mirror.
    val isBleDegraded by viewModel.isBleDegraded.collectAsState()
    val isSystemBrowse by viewModel.isSystemBrowse.collectAsState()
    val searchQuery by viewModel.searchQuery.collectAsState()
    val searchState by viewModel.searchState.collectAsState()
    val favorites by viewModel.favorites.collectAsState()
    val showFavoritesOnly by viewModel.showFavoritesOnly.collectAsState()
    val statusFilter by viewModel.statusFilter.collectAsState()
    val libraryStates by viewModel.libraryStates.collectAsState()
    val tags by viewModel.tags.collectAsState()
    val fileTags by viewModel.fileTags.collectAsState()
    val activeTagFilter by viewModel.activeTagFilter.collectAsState()
    val folderSort by viewModel.folderSortOrder.collectAsState()
    val fileSort by viewModel.fileSortOrder.collectAsState()
    val restoreScrollTo by viewModel.restoreScrollTo.collectAsState()
    val hasMore by viewModel.hasMore.collectAsState()
    val loadingMore by viewModel.loadingMore.collectAsState()
    val contentState = BrowseContentState(folderSort, fileSort, currentPath, restoreScrollTo)
 
    var isSearchMode by rememberSaveable { mutableStateOf(false) }
    var showTagMenuForFile by remember { mutableStateOf<MediaFile?>(null) }
    var selectionMode by remember { mutableStateOf(false) }
    val visibleItems = remember(browseState, favorites, showFavoritesOnly, statusFilter, libraryStates, fileTags, activeTagFilter) {
        visibleBrowseItems(browseState, favorites, showFavoritesOnly, statusFilter, libraryStates, fileTags, activeTagFilter)
    }
    val visibleFiles = if (isSearchMode) {
        (searchState as? SearchState.Results)?.result?.files.orEmpty()
    } else visibleItems.files
    val selectedPaths = remember { mutableStateMapOf<String, Unit>() }
    // Downloads and deletion always use the exact visible subset in displayed order.
    val selectedFiles by remember(visibleFiles) {
        derivedStateOf {
            if (selectedPaths.isEmpty()) emptyList() else visibleFiles.filter { it.relativePath in selectedPaths }
        }
    }
    var showBatchDeleteConfirm by remember { mutableStateOf(false) }

    // Task 5: Snackbar host for the BLE-degraded "video disabled" message.
    // Launched in a coroutine scope by onVideoDisabledClick below.
    val snackbarHostState = remember { SnackbarHostState() }
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val videoDisabledMessage = stringResource(R.string.ble_video_disabled_message)
    val onVideoDisabledClick = remember(scope, videoDisabledMessage) {
        {
            scope.launch {
                snackbarHostState.showSnackbar(videoDisabledMessage)
            }
            Unit
        }
    }

    LaunchedEffect(currentPath) {
        selectionMode = false
        selectedPaths.clear()
        showBatchDeleteConfirm = false
    }
 
    LaunchedEffect(Unit) {
        if (browseState is BrowseState.Idle) {
            viewModel.loadRoots()
        }
        viewModel.loadTags()
    }

    // Surface download-related toast messages emitted by the ViewModel.
    val toastMessage by viewModel.toastMessage.collectAsState()
    val toastContext = LocalContext.current
    LaunchedEffect(toastMessage) {
        toastMessage?.let { msg ->
            Toast.makeText(toastContext, msg, Toast.LENGTH_SHORT).show()
            viewModel.onToastShown()
        }
    }
 
    LaunchedEffect(visibleFiles) {
        if (selectionMode) {
            selectedPaths.keys.retainAll(visibleFiles.mapTo(HashSet()) { it.relativePath })
            if (selectedPaths.isEmpty()) {
                selectionMode = false
                showBatchDeleteConfirm = false
            }
        }
    }

    val isCollectionView = browseState is BrowseState.TagCollection
 
    BackHandler(enabled = selectionMode || isSearchMode || showFavoritesOnly || viewModel.canGoBack() || isCollectionView) {
        when {
            selectionMode -> {
                selectionMode = false
                selectedPaths.clear()
            }
            isSearchMode -> {
                isSearchMode = false
                viewModel.clearSearch()
            }
            showFavoritesOnly -> viewModel.setShowFavoritesOnly(false)
            isCollectionView -> onExitBrowse()
            viewModel.canGoBack() -> viewModel.navigateBack()
        }
    }
 
    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        snackbarHost = { SnackbarHost(snackbarHostState) },
        topBar = {
            if (selectionMode) {
                TopAppBar(
                    title = {
                        Text(
                            text = stringResource(R.string.browse_selected_count, selectedFiles.size),
                            fontWeight = androidx.compose.ui.text.font.FontWeight.Bold,
                        )
                    },
                    navigationIcon = {
                        IconButton(onClick = {
                            selectionMode = false
                            selectedPaths.clear()
                        }) {
                            Icon(
                                imageVector = Icons.Filled.Close,
                                contentDescription = stringResource(R.string.browse_cancel_selection)
                            )
                        }
                    },
                    actions = {
                        if (visibleFiles.isNotEmpty()) {
                            val isAllSelected = selectedFiles.size == visibleFiles.size
                            TextButton(onClick = {
                                if (isAllSelected) {
                                    selectedPaths.clear()
                                } else {
                                    selectedPaths.clear()
                                    selectedPaths.putAll(visibleFiles.associate { it.relativePath to Unit })
                                }
                            }) {
                                Text(
                                    text = stringResource(if (isAllSelected) R.string.browse_deselect_all else R.string.browse_select_all),
                                    color = if (isAllSelected) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                        }
                    },
                    colors = TopAppBarDefaults.topAppBarColors(
                        containerColor = MaterialTheme.colorScheme.surfaceVariant,
                    ),
                )
            } else {
                val collectionTitle = (browseState as? BrowseState.TagCollection)?.title
                BrowseTopBar(
                    isSearchMode = isSearchMode,
                    searchQuery = searchQuery,
                    onSearchQueryChange = viewModel::updateSearchQuery,
                    onSearch = viewModel::search,
                    scopedSearch = currentPath.isNotEmpty(),
                    onClearSearch = {
                        isSearchMode = false
                        viewModel.clearSearch()
                    },
                    title = when {
                        showFavoritesOnly -> stringResource(R.string.browse_favorites)
                        collectionTitle != null -> collectionTitle
                        isSystemBrowse && currentPath.isEmpty() -> stringResource(R.string.browse_drives)
                        currentPath.isEmpty() -> stringResource(R.string.browse_libraries)
                        else -> currentPath.replace('\\', '/').trimEnd('/').substringAfterLast('/').ifEmpty { currentPath }
                    },
                    onBack = when {
                        showFavoritesOnly -> ({ viewModel.setShowFavoritesOnly(false) })
                        isCollectionView -> onExitBrowse
                        viewModel.canGoBack() -> ({ viewModel.navigateBack() })
                        else -> null
                    },
                    showLibraryActions = currentPath.isEmpty() && !showFavoritesOnly && !isCollectionView,
                    showFavoritesAction = !showFavoritesOnly && !isCollectionView && browseState !is BrowseState.SystemDrives,
                    isSystemBrowse = isSystemBrowse,
                    onToggleSystemMode = {
                        if (isSystemBrowse) viewModel.loadRoots() else viewModel.loadSystemDrives()
                    },
                    onShowFavorites = { viewModel.setShowFavoritesOnly(true) },
                    showSortAndSearch = !showFavoritesOnly,
                    folderSort = folderSort,
                    fileSort = fileSort,
                    onFolderSortChange = viewModel::setFolderSortOrder,
                    onFileSortChange = viewModel::setFileSortOrder,
                    showSearch = !showFavoritesOnly && !isCollectionView,
                    onEnterSearch = { isSearchMode = true },
                )
            }
        },
        bottomBar = {
            if (selectionMode && selectedFiles.isNotEmpty()) {
                BottomAppBar(
                    containerColor = MaterialTheme.colorScheme.surfaceVariant,
                    tonalElevation = 8.dp,
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                    ) {
                        androidx.compose.material3.OutlinedButton(
                            onClick = {
                                showBatchDeleteConfirm = true
                            },
                            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
                            colors = ButtonDefaults.outlinedButtonColors(
                                contentColor = MaterialTheme.colorScheme.error
                            ),
                            border = BorderStroke(
                                1.dp,
                                MaterialTheme.colorScheme.error.copy(alpha = 0.5f)
                            )
                        ) {
                            Text(stringResource(R.string.browse_delete_selected))
                        }
                        Button(
                            onClick = {
                                viewModel.downloadFiles(selectedFiles.toList())
                                selectionMode = false
                                selectedPaths.clear()
                            },
                            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp)
                        ) {
                            Text(stringResource(R.string.browse_download_selected))
                        }
                    }
                }
            }
        }
    ) { innerPadding ->
        var itemForActions by remember { mutableStateOf<Any?>(null) }
        // Stable callback refs so the grid content can skip recomposition when
        // these don't change (isFavorite only rebuilds when the favorites set does).
        val onToggleFavoriteCb: (MediaFile) -> Unit = remember(viewModel) {
            { file -> viewModel.toggleFavorite(file) }
        }
        val isFavoriteCb: (String) -> Boolean = remember(favorites) {
            { relativePath -> relativePath in favorites }
        }
        val toggleSelected = remember {
            { file: MediaFile ->
                val path = file.relativePath
                if (path in selectedPaths) selectedPaths.remove(path) else selectedPaths[path] = Unit
                selectionMode = selectedPaths.isNotEmpty()
            }
        }
        val onFileLongClickCb: (MediaFile) -> Unit = remember(selectionMode) {
            { file: MediaFile -> if (!selectionMode) toggleSelected(file) }
        }
        val handleVideoClick = if (selectionMode) toggleSelected else onVideoClick
        val handleTextClick = if (selectionMode) toggleSelected else onTextClick
        val handleImageClick: (MediaFile, List<MediaFile>) -> Unit =
            if (selectionMode) { file, _ -> toggleSelected(file) } else onImageClick
        var itemToDelete by remember { mutableStateOf<Any?>(null) }
        var showDeleteConfirm by remember { mutableStateOf(false) }
        var deleteRecursive by remember { mutableStateOf(true) }
        val context = LocalContext.current
        val deleteState by viewModel.deleteState.collectAsState()
 
        LaunchedEffect(deleteState) {
            when (val state = deleteState) {
                is com.juziss.localmediahub.viewmodel.DeleteState.Success -> {
                    Toast.makeText(context, state.message, Toast.LENGTH_SHORT).show()
                    if (isSearchMode) viewModel.search()
                    viewModel.clearDeleteState()
                    itemToDelete = null
                    showDeleteConfirm = false
                }
                is com.juziss.localmediahub.viewmodel.DeleteState.Error -> {
                    Toast.makeText(context, context.getString(R.string.browse_error_toast, state.message), Toast.LENGTH_LONG).show()
                    viewModel.clearDeleteState()
                }
                else -> {}
            }
        }
 
        // Action Sheet / Dialog for Long-press options
        if (itemForActions != null) {
            val item = itemForActions!!
            QuickActionsDialog(
                item = item,
                onEditTags = { file ->
                    showTagMenuForFile = file
                    itemForActions = null
                },
                onDownloadFile = { file ->
                    viewModel.downloadFile(file)
                    itemForActions = null
                },
                onDeleteFile = { file ->
                    itemToDelete = file
                    showDeleteConfirm = true
                    itemForActions = null
                },
                onDownloadFolder = { folder ->
                    viewModel.downloadFolder(folder)
                    itemForActions = null
                },
                onDeleteFolder = { folder ->
                    itemToDelete = folder
                    showDeleteConfirm = true
                    deleteRecursive = true
                    itemForActions = null
                },
                onDismiss = { itemForActions = null },
                onMarkStatus = { file, status -> viewModel.setStatus(file.path, status) },
            )
        }
 
        // Delete Confirmation Dialog
        if (showDeleteConfirm && itemToDelete != null) {
            val item = itemToDelete!!
            DeleteConfirmDialog(
                item = item,
                deleteRecursive = deleteRecursive,
                onRecursiveChange = { deleteRecursive = it },
                onConfirm = { path, recursive -> viewModel.deletePath(path, recursive) },
                onDismiss = { showDeleteConfirm = false },
            )
        }

        if (showBatchDeleteConfirm && selectedFiles.isNotEmpty()) {
            AlertDialog(
                onDismissRequest = { showBatchDeleteConfirm = false },
                title = { Text(stringResource(R.string.browse_confirm_delete_title)) },
                text = { Text(stringResource(R.string.browse_confirm_batch_delete, selectedFiles.size)) },
                confirmButton = {
                    TextButton(
                        onClick = {
                            showBatchDeleteConfirm = false
                            viewModel.deletePaths(selectedFiles.map { it.relativePath })
                            selectionMode = false
                            selectedPaths.clear()
                        }
                    ) {
                        Text(stringResource(R.string.browse_delete), color = MaterialTheme.colorScheme.error)
                    }
                },
                dismissButton = {
                    TextButton(onClick = { showBatchDeleteConfirm = false }) {
                        Text(stringResource(R.string.browse_cancel))
                    }
                }
            )
        }
 
        // Loading Overlay for Deletion
        if (deleteState is com.juziss.localmediahub.viewmodel.DeleteState.Loading) {
            DeleteLoadingDialog()
        }
 
        val taggedFile = showTagMenuForFile
        if (taggedFile != null) {
            TagMenuDialog(
                file = taggedFile,
                tags = tags,
                fileTags = viewModel.getTagsForFile(taggedFile.relativePath),
                onTagFile = { id -> viewModel.tagFile(id, taggedFile.relativePath) },
                onUntagFile = { id -> viewModel.untagFile(id, taggedFile.relativePath) },
                onDismiss = { showTagMenuForFile = null },
            )
        }
 
        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(top = innerPadding.calculateTopPadding(), bottom = innerPadding.calculateBottomPadding()),
        ) {
            if (!isSearchMode && (browseState is BrowseState.Browsed || browseState is BrowseState.SystemBrowsed)) {
                BrowseFilterChipsRow(
                    statusFilter = statusFilter,
                    onSelect = {
                        viewModel.setStatusFilter(it)
                        viewModel.saveScrollPosition(currentPath, 0)
                    },
                )
            }
            Box(modifier = Modifier.weight(1f)) {
                when {
                    isSearchMode -> BrowseSearchView(
                        searchState = searchState,
                        searchQuery = searchQuery,
                        onClearSearch = {
                            isSearchMode = false
                            viewModel.clearSearch()
                        },
                        onBrowseFolder = if (isSystemBrowse) viewModel::browseSystemPath else viewModel::browseFolder,
                        onVideoClick = handleVideoClick,
                        onImageClick = handleImageClick,
                        onTextClick = handleTextClick,
                        onRetry = viewModel::search,
                        onResetQuery = viewModel::clearSearch,
                        isSystemBrowse = isSystemBrowse,
                        isSelected = { it in selectedPaths },
                        videoEnabled = !isBleDegraded || selectionMode,
                        onVideoDisabledClick = onVideoDisabledClick,
                        onToggleFavorite = onToggleFavoriteCb,
                        isFavorite = isFavoriteCb,
                        getThumbnailUrl = viewModel::getThumbnailUrl,
                        onFileLongClick = onFileLongClickCb,
                        modifier = Modifier.fillMaxSize().imePadding(),
                    )
                    else -> BrowseStateContent(
                        browseState = browseState,
                        state = contentState,
                        isSystemBrowse = isSystemBrowse,
                        tags = tags,
                        activeTagFilter = activeTagFilter,
                        onVideoClick = handleVideoClick,
                        onImageClick = handleImageClick,
                        onTextClick = handleTextClick,
                        onToggleFavorite = onToggleFavoriteCb,
                        isFavorite = isFavoriteCb,
                        onFileLongClick = onFileLongClickCb,
                        onFolderLongClick = { folder -> itemForActions = folder },
                        onRetry = viewModel::refreshCurrentDirectory,
                        onBrowseFolder = viewModel::browseFolder,
                        onBrowseSystemPath = viewModel::browseSystemPath,
                        onActiveTagFilterChange = viewModel::setActiveTagFilter,
                        onSaveScrollPosition = viewModel::saveScrollPosition,
                        onConsumeRestoreScroll = viewModel::consumeRestoreScroll,
                        getScrollPosition = viewModel::getScrollPosition,
                        getThumbnailUrl = viewModel::getThumbnailUrl,
                        innerPadding = PaddingValues(0.dp),
                        isSelected = { it in selectedPaths },
                        // Task 5: video cards render greyed + intercept click to the
                        // Snackbar while BLE degraded mode is active.
                        videoEnabled = !isBleDegraded || selectionMode,
                        onVideoDisabledClick = onVideoDisabledClick,
                        // Paged folder browse: infinite scroll near the grid tail.
                        onLoadMore = viewModel::loadMore,
                        hasMore = hasMore,
                        loadingMore = loadingMore,
                        decorationFor = viewModel::decorationFor,
                        onFolderToggleFavorite = viewModel::toggleFavoriteFolder,
                        items = visibleItems,
                        onResetFilters = {
                            viewModel.setShowFavoritesOnly(false)
                            viewModel.setActiveTagFilter(null)
                            viewModel.setStatusFilter(null)
                            viewModel.saveScrollPosition(currentPath, 0)
                        },
                    )
                }
            }
        }
    }
}
 
