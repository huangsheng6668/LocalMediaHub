package com.juziss.localmediahub.ui.component.reader

import androidx.compose.ui.text.font.FontFamily
import com.juziss.localmediahub.data.ReaderFontFamily

internal fun ReaderFontFamily.toFontFamily(): FontFamily = when (this) {
    ReaderFontFamily.SYSTEM -> FontFamily.Default
    // The optional Kaiti typeface is not bundled. Keep its serif fallback.
    ReaderFontFamily.SERIF, ReaderFontFamily.KAITI -> FontFamily.Serif
    ReaderFontFamily.MONO -> FontFamily.Monospace
}
