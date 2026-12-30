package com.juziss.localmediahub.ui.screen

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.ArrowForward
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import coil3.SingletonImageLoader
import coil3.compose.AsyncImage
import com.juziss.localmediahub.R
import com.juziss.localmediahub.data.MediaFile
import com.juziss.localmediahub.ui.component.VerticalScrollbar
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.launch

@Composable
fun ImagePreviewScreen(
    currentFile: MediaFile,
    imageList: List<MediaFile>,
    onBack: () -> Unit,
    getOriginalUrl: (MediaFile) -> String,
    onImageVisible: (MediaFile) -> Unit = {},
) {
    // MainActivity updates currentFile as we scroll. Resolve the starting image
    // only when opening the list, before the first visible-item callback.
    val start = remember(imageList) { imageList.indexOfFirst { it.previewPath == currentFile.previewPath } }
    val files = if (start < 0) listOf(currentFile) else imageList
    val listState = rememberLazyListState(initialFirstVisibleItemIndex = start.coerceAtLeast(0))
    val index by remember(listState, files.size) {
        derivedStateOf {
            val layout = listState.layoutInfo
            val dominant = layout.visibleItemsInfo.maxByOrNull {
                minOf(it.offset + it.size, layout.viewportEndOffset) - maxOf(it.offset, layout.viewportStartOffset)
            }
            (dominant?.index ?: listState.firstVisibleItemIndex).coerceIn(files.indices)
        }
    }
    val selected = files[index]
    val zoom = remember(selected.previewPath) { mutableStateOf(PreviewZoom()) }
    val zoomed by remember(zoom) { derivedStateOf { zoom.value.scale > 1f } }
    val scope = rememberCoroutineScope()
    var controls by remember { mutableStateOf(true) }
    var timer by remember { mutableIntStateOf(0) }
    val accessibility = LocalAccessibilityManager.current
    val scrolling = listState.isScrollInProgress
    fun showControls() {
        controls = true
        timer++
    }
    fun navigate(to: Int) {
        if (to !in files.indices) return
        showControls()
        zoom.value = PreviewZoom()
        scope.launch { listState.scrollToItem(to) }
    }

    LaunchedEffect(controls, timer, scrolling) {
        if (!controls || scrolling) return@LaunchedEffect
        val timeout = accessibility?.calculateRecommendedTimeoutMillis(
            4000L, containsIcons = true, containsText = true, containsControls = true,
        ) ?: 4000L
        delay(timeout)
        controls = false
    }
    val onVisible by rememberUpdatedState(onImageVisible)
    LaunchedEffect(listState, files) {
        snapshotFlow { if (listState.isScrollInProgress) null else files.getOrNull(index) }
            .filterNotNull()
            .distinctUntilChanged()
            .collect { onVisible(it) }
    }

    BoxWithConstraints(Modifier.fillMaxSize().background(Color.Black)) {
        val viewportHeight = maxHeight
        val dimensions = IntSize(constraints.maxWidth.coerceIn(1, 2048), constraints.maxHeight.coerceIn(1, 2048))
        val context = LocalContext.current
        val lifecycle = LocalLifecycleOwner.current.lifecycle
        val requests = remember(context, dimensions, imageList) { PreviewRequests(context, dimensions) }
        val latestUrl by rememberUpdatedState(getOriginalUrl)
        // Suspend for the settled image only. A fling, navigation or background
        // transition cancels both pending requests through structured concurrency.
        LaunchedEffect(requests, lifecycle, index, scrolling) {
            if (scrolling || files.size < 2) return@LaunchedEffect
            lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
                delay(250)
                val visible = listState.layoutInfo.visibleItemsInfo.map { it.index }
                val loader = SingletonImageLoader.get(context)
                for (neighbor in adjacentImages(index, files.size, visible)) {
                    val file = files[neighbor]
                    val url = latestUrl(file)
                    if (url.isNotBlank()) launch { loader.execute(requests.build(file, url)) }
                }
            }
        }
        LazyColumn(
            state = listState,
            modifier = Modifier.fillMaxSize(),
            userScrollEnabled = !zoomed,
        ) {
            itemsIndexed(files, key = { _, file -> file.previewPath }) { itemIndex, file ->
                ZoomableImageItem(
                    file = file,
                    imageUrl = getOriginalUrl(file),
                    requests = requests,
                    viewportHeight = viewportHeight,
                    zoom = if (itemIndex == index) zoom else remember { mutableStateOf(PreviewZoom()) },
                    onTap = { if (controls) controls = false else showControls() },
                )
            }
        }

        if (controls && files.size > 1 && !zoomed) {
            VerticalScrollbar(
                listState = listState,
                itemCount = files.size,
                modifier = Modifier.align(Alignment.CenterEnd).fillMaxHeight().systemBarsPadding(),
                onDragStateChanged = { if (it) showControls() },
            )
        }
        AnimatedVisibility(
            visible = controls,
            enter = fadeIn(),
            exit = fadeOut(),
            modifier = Modifier.align(Alignment.TopCenter),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth()
                    .background(Brush.verticalGradient(listOf(Color.Black.copy(alpha = 0.85f), Color.Transparent)))
                    .statusBarsPadding().displayCutoutPadding().padding(start = 4.dp, end = 20.dp, bottom = 20.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                IconButton(onClick = onBack) {
                    Icon(Icons.AutoMirrored.Filled.ArrowBack, stringResource(R.string.a11y_back), tint = Color.White)
                }
                Column(modifier = Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite }) {
                    Text(
                        selected.name, maxLines = 1, overflow = TextOverflow.Ellipsis, color = Color.White,
                        style = MaterialTheme.typography.titleMedium,
                    )
                    Text(
                        stringResource(R.string.preview_position, index + 1, files.size),
                        color = Color.White, style = MaterialTheme.typography.labelMedium,
                    )
                }
            }
        }
        AnimatedVisibility(
            visible = controls,
            enter = fadeIn(),
            exit = fadeOut(),
            modifier = Modifier.align(Alignment.BottomCenter),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth()
                    .background(Brush.verticalGradient(listOf(Color.Transparent, Color.Black.copy(alpha = 0.85f))))
                    .navigationBarsPadding().displayCutoutPadding().padding(vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceEvenly,
            ) {
                val buttons = IconButtonDefaults.iconButtonColors(
                    contentColor = Color.White, disabledContentColor = Color.White.copy(alpha = 0.35f),
                )
                IconButton(onClick = { navigate(index - 1) }, enabled = index > 0, colors = buttons) {
                    Icon(Icons.AutoMirrored.Filled.ArrowBack, stringResource(R.string.preview_previous))
                }
                TextButton(onClick = {
                    showControls()
                    zoom.value = if (zoomed) PreviewZoom() else PreviewZoom(2f)
                }) {
                    Text(stringResource(if (zoomed) R.string.preview_reset else R.string.preview_zoom), color = Color.White)
                }
                IconButton(onClick = { navigate(index + 1) }, enabled = index < files.lastIndex, colors = buttons) {
                    Icon(Icons.AutoMirrored.Filled.ArrowForward, stringResource(R.string.preview_next))
                }
            }
        }
    }
}

internal data class PreviewZoom(val scale: Float = 1f, val pan: Offset = Offset.Zero) {
    fun transform(
        change: Float, drag: Offset, focus: Offset, bounds: IntSize, content: IntSize = bounds,
    ): PreviewZoom {
        val next = (scale * change).coerceIn(1f, 5f)
        if (next == 1f) return PreviewZoom()
        val fromCenter = focus - Offset(bounds.width / 2f, bounds.height / 2f)
        val offset = fromCenter + (pan - fromCenter) * (next / scale) + drag
        // Landscape images may occupy only a small part of the viewport.
        val maxX = ((content.width * next - bounds.width) / 2).coerceAtLeast(0f)
        val maxY = ((content.height * next - bounds.height) / 2).coerceAtLeast(0f)
        return PreviewZoom(next, Offset(offset.x.coerceIn(-maxX, maxX), offset.y.coerceIn(-maxY, maxY)))
    }
}

@Composable
private fun ZoomableImageItem(
    file: MediaFile,
    imageUrl: String,
    requests: PreviewRequests,
    viewportHeight: Dp,
    zoom: MutableState<PreviewZoom>,
    onTap: () -> Unit,
) {
    var retry by remember(imageUrl, file, requests) { mutableIntStateOf(0) }
    val request = remember(imageUrl, file, requests, retry) { requests.build(file, imageUrl, retry > 0) }
    var loading by remember(request, retry) { mutableStateOf(true) }
    var failed by remember(request, retry) { mutableStateOf(false) }
    var contentSize by remember(request) { mutableStateOf(IntSize.Zero) }
    val tap by rememberUpdatedState(onTap)
    Box(
        modifier = Modifier.fillMaxWidth().heightIn(min = viewportHeight).clipToBounds()
            .pointerInput(zoom) {
                detectTapGestures(
                    onTap = { tap() },
                    onDoubleTap = { point ->
                        zoom.value = if (zoom.value.scale > 1f) PreviewZoom()
                            else zoom.value.transform(2f, Offset.Zero, point, size, contentSize)
                    },
                )
            }
            .pointerInput(zoom) {
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                    do {
                        val event = awaitPointerEvent(PointerEventPass.Initial)
                        val pointers = event.changes.count { it.pressed }
                        val drag = event.calculatePan()
                        if (pointers > 1 || (zoom.value.scale > 1f && pointers > 0 && drag != Offset.Zero)) {
                            val focus = event.calculateCentroid(useCurrent = false)
                            if (focus != Offset.Unspecified) {
                                zoom.value = zoom.value.transform(event.calculateZoom(), drag, focus, size, contentSize)
                            }
                            event.changes.forEach { it.consume() }
                        }
                    } while (event.changes.any { it.pressed })
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        key(retry) {
            AsyncImage(
                model = request,
                contentDescription = file.name,
                modifier = Modifier.fillMaxWidth().onSizeChanged { contentSize = it }.graphicsLayer {
                    val current = zoom.value
                    scaleX = current.scale
                    scaleY = current.scale
                    translationX = current.pan.x
                    translationY = current.pan.y
                },
                contentScale = ContentScale.FillWidth,
                onLoading = { loading = true },
                onSuccess = {
                    loading = false
                    failed = false
                },
                onError = {
                    loading = false
                    failed = true
                    zoom.value = PreviewZoom()
                },
            )
        }
        if (loading) {
            val label = stringResource(R.string.preview_loading)
            CircularProgressIndicator(
                modifier = Modifier.size(32.dp).semantics { contentDescription = label },
                color = Color.White, strokeWidth = 2.dp,
            )
        } else if (failed) {
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Text(stringResource(R.string.preview_load_error), color = Color.White)
                TextButton(onClick = { retry++ }) {
                    Text(stringResource(R.string.retry), color = Color.White)
                }
            }
        }
    }
}
