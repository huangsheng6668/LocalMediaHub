package com.juziss.localmediahub.ui.screen

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.IntSize
import org.junit.Assert.assertEquals
import org.junit.Test

class PreviewZoomTest {
    private val bounds = IntSize(200, 400)
    private val center = Offset(100f, 200f)

    @Test
    fun zoomKeepsFocalPointAndBoundsPan() {
        val zoom = PreviewZoom().transform(2f, Offset.Zero, Offset(25f, 40f), bounds)
        assertEquals(Offset(75f, 160f), zoom.pan)
        val edge = zoom.transform(1f, Offset(500f, -1500f), center, bounds)
        assertEquals(Offset(100f, -200f), edge.pan)
        assertEquals(PreviewZoom(), edge.transform(0.4f, Offset.Zero, center, bounds))
    }

    @Test
    fun letterboxedPhotoStaysCenteredVertically() {
        val zoom = PreviewZoom().transform(2f, Offset(0f, 500f), center, bounds, IntSize(200, 100))
        assertEquals(Offset.Zero, zoom.pan)
    }

    @Test
    fun zoomNeverExceedsFiveTimes() {
        assertEquals(5f, PreviewZoom().transform(50f, Offset.Zero, center, bounds).scale)
    }
}
