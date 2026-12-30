package com.juziss.localmediahub.ble

import com.juziss.localmediahub.data.SavedConnection
import com.juziss.localmediahub.di.BleSessionBinding
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Test

/**
 * Smoke test that the production wiring shape (constructor + DI-style assembly)
 * produces a non-null controller. The real Hilt provider lives in
 * [com.juziss.localmediahub.di.BleModule]; this test mirrors its construction
 * using a fake [BlePeripheralManager] so no Android framework BLE stack is
 * required.
 */
class BleModuleTest {

    private class NoopPeripheralManager : BlePeripheralManager {
        var onStart: () -> Unit = {}
        var stops = 0
        override fun startAdvertising() = onStart()
        override fun stopAdvertising() { stops++ }
        override fun setOnAdvertisingStarted(cb: (Boolean) -> Unit) {}
        override fun setOnRawFrameReceived(cb: (ByteArray) -> Unit) {}
        override fun setOnPeerConnected(cb: () -> Unit) {}
        override fun setOnPeerDisconnected(cb: () -> Unit) {}
        override fun notifyPayload(payload: ByteArray): Boolean = false
        override fun disconnectPeer() {}
        override fun isAdapterUsable(): Boolean = false
    }

    @Test
    fun bleController_constructsWithPeripheralManagerDeps() {
        val controller = BleController(
            peripheralManager = NoopPeripheralManager(),
            bleTransportFallback = BleTransportFallback(),
            bleEnabledFlow = MutableStateFlow(false),
            bleHardwareAvailable = { false },
            saveBleEnabled = {},
            bleKeyProvider = { "test-token" },
        )
        assertNotNull(controller)
    }

    @Test
    fun advertisingUsesACompleteSnapshotAndClosesPreviousSessions() {
        val binding = BleSessionBinding()
        val peripheral = NoopPeripheralManager()
        val advertisedKeys = mutableListOf<String>()
        peripheral.onStart = { advertisedKeys += binding.key }
        val controller = BleController(
            peripheralManager = peripheral,
            bleTransportFallback = BleTransportFallback(),
            bleEnabledFlow = MutableStateFlow(true),
            bleHardwareAvailable = { true },
            saveBleEnabled = {},
            bleKeyProvider = { binding.key },
        )
        binding.apply(controller, SavedConnection("one", "auth", "dedicated", true))
        controller.markConnected()
        binding.apply(controller, SavedConnection("one", "changed", "dedicated", true))
        assertEquals(BleConnState.CONNECTED, controller.connectionState.value)
        assertEquals(0, peripheral.stops)
        binding.apply(controller, SavedConnection("two", "auth", "dedicated", true))
        assertEquals(BleConnState.ADVERTISING, controller.connectionState.value)
        binding.apply(controller, SavedConnection("two", "auth", "", true))
        binding.apply(controller, SavedConnection("two", "", "", true))
        assertEquals(listOf("dedicated", "dedicated", "auth", ""), advertisedKeys)
        assertEquals(3, peripheral.stops)
        binding.apply(controller, SavedConnection("two", "", "", false))
        assertEquals(BleConnState.DISABLED, controller.connectionState.value)
        assertEquals(4, peripheral.stops)
    }
}
