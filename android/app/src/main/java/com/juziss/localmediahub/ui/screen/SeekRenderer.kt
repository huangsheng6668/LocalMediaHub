package com.juziss.localmediahub.ui.screen

import android.content.Context
import android.os.Handler
import androidx.media3.common.C
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.ForwardingRenderer
import androidx.media3.exoplayer.Renderer
import androidx.media3.exoplayer.audio.AudioRendererEventListener
import androidx.media3.exoplayer.metadata.MetadataOutput
import androidx.media3.exoplayer.text.TextOutput
import androidx.media3.exoplayer.video.VideoRendererEventListener

internal class SeekRendererFactory(context: Context, private val control: SeekLoadControl) :
    DefaultRenderersFactory(context) {
    override fun createRenderers(
        eventHandler: Handler,
        videoListener: VideoRendererEventListener,
        audioListener: AudioRendererEventListener,
        textOutput: TextOutput,
        metadataOutput: MetadataOutput,
    ): Array<Renderer> {
        val renderers = super.createRenderers(eventHandler, videoListener, audioListener, textOutput, metadataOutput)
        for ((index, renderer) in renderers.withIndex()) {
            if (renderer.trackType == C.TRACK_TYPE_VIDEO) renderers[index] = SeekRenderer(renderer, control)
        }
        return renderers
    }
}

/** Media3 installs its wakeup listener on enable. A seek can stop and restart
 * the renderer without enabling it again, so keep the binding through stop. */
internal class SeekRenderer(renderer: Renderer, private val control: SeekLoadControl) :
    ForwardingRenderer(renderer) {
    private var wakeup: Renderer.WakeupListener? = null

    override fun handleMessage(messageType: Int, message: Any?) {
        super.handleMessage(messageType, message)
        if (messageType == Renderer.MSG_SET_WAKEUP_LISTENER) {
            wakeup = message as Renderer.WakeupListener
            control.video = this
        }
    }

    fun pendingWakeup(): Renderer.WakeupListener? =
        if (state == Renderer.STATE_ENABLED && stream?.isReady == true) wakeup else null

    private fun detach() {
        if (control.video === this) control.video = null
        wakeup = null
    }

    override fun disable() {
        detach()
        super.disable()
    }

    override fun reset() {
        detach()
        super.reset()
    }

    override fun release() {
        detach()
        super.release()
    }
}
