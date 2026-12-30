package com.juziss.localmediahub.di

import com.juziss.localmediahub.util.ApplicationScope
import android.bluetooth.BluetoothManager
import android.content.Context
import com.juziss.localmediahub.ble.AndroidBlePeripheralManager
import com.juziss.localmediahub.ble.BleController
import com.juziss.localmediahub.ble.BlePeripheralManager
import com.juziss.localmediahub.ble.BleTransportFallback
import com.juziss.localmediahub.data.SavedConnection
import com.juziss.localmediahub.data.ServerConfigStore
import dagger.Module
import dagger.Provides
import dagger.hilt.InstallIn
import dagger.hilt.android.qualifiers.ApplicationContext
import dagger.hilt.components.SingletonComponent
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.launch
import javax.inject.Named
import javax.inject.Singleton

@Module
@InstallIn(SingletonComponent::class)
object BleModule {

    @Provides
    @Singleton
    fun providePeripheralManager(
        @ApplicationContext context: Context,
    ): AndroidBlePeripheralManager = AndroidBlePeripheralManager(context)

    @Provides
    fun providePeripheralManagerInterface(
        impl: AndroidBlePeripheralManager,
    ): BlePeripheralManager = impl

    @Provides
    @Singleton
    fun provideBleController(
        peripheralManager: AndroidBlePeripheralManager,
        bleTransportFallback: BleTransportFallback,
        store: ServerConfigStore,
        @ApplicationContext context: Context,
        @ApplicationScope appScope: kotlinx.coroutines.CoroutineScope,
    ): BleController {
        val hardwareAvailable: () -> Boolean = {
            val mgr = context.getSystemService(Context.BLUETOOTH_SERVICE) as? BluetoothManager
            mgr?.adapter?.isEnabled == true
        }
        val binding = BleSessionBinding()
        val controller = BleController(
            peripheralManager = peripheralManager,
            bleTransportFallback = bleTransportFallback,
            bleEnabledFlow = store.bleEnabled,
            bleHardwareAvailable = hardwareAvailable,
            saveBleEnabled = { enabled -> store.saveBleEnabled(enabled) },
            bleKeyProvider = { binding.key },
        )
        // Never start advertising before the first complete settings snapshot.
        appScope.launch {
            store.connection.collect { binding.apply(controller, it) }
        }
        return controller
    }

    /**
     * Task 3: provides the BLE fallback reassembly engine as a Hilt singleton.
     *
     * [BleTransportFallback]'s constructor has all-default parameters so tests
     * can inject deterministic clocks; annotating that constructor `@Inject`
     * made Kotlin's synthetic no-arg constructor ALSO injectable, which Hilt
     * rejected ("may only contain one injected constructor"). Providing it
     * here keeps the test-friendly defaults while giving Hilt exactly one
     * binding to use in production.
     */
    @Provides
    @Singleton
    fun provideBleTransportFallback(): BleTransportFallback = BleTransportFallback()

    /**
     * Task 2: exposes the persisted `bleEnabled` flag as a qualified `Flow`
     * for [com.juziss.localmediahub.viewmodel.BleSettingsViewModel]'s
     * three-signal auto-connect trigger. Qualifier avoids colliding with
     * [provideBleController]'s unqualified `Flow<Boolean>` parameter.
     */
    @Provides
    @Named("bleEnabled")
    fun provideBleEnabledFlow(store: ServerConfigStore): Flow<Boolean> = store.bleEnabled
}

/** One DataStore collector owns updates. A synchronous GATT callback reads the effective key. */
internal class BleSessionBinding {
    @Volatile
    var key = ""
        private set

    private var origin: String? = null
    private var enabled = false

    fun apply(controller: BleController, saved: SavedConnection) {
        val nextKey = BleController.resolveBleKey(saved.bleToken, saved.token)
        val changed = origin != saved.url || key != nextKey
        if (!changed && enabled == saved.bleEnabled) return
        val initial = origin == null
        if (enabled) {
            // Close the old GATT server and invalidate its pending transfers
            // before making the new credentials available to any peer.
            controller.evaluateAvailability(false)
        }
        key = nextKey
        origin = saved.url
        enabled = saved.bleEnabled
        if (initial || enabled) controller.evaluateAvailability(enabled)
    }
}
