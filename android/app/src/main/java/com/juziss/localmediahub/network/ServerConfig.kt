package com.juziss.localmediahub.network

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import javax.inject.Inject
import javax.inject.Singleton

/** Keep the URL and bearer value under one lock for the shared HTTP interceptor. */
@Singleton
class ServerConfig @Inject constructor() {
    private val _baseUrl = MutableStateFlow("")
    val baseUrl: StateFlow<String> = _baseUrl.asStateFlow()

    private val _token = MutableStateFlow("")
    val token: StateFlow<String> = _token.asStateFlow()

    /** Invalidate media caches without copying credentials into cache keys. */
    @get:Synchronized
    internal var mediaVersion = 0L
        private set

    @Synchronized
    fun setBaseUrl(url: String) {
        val normalized = url.trimEnd('/')
        if (normalized != _baseUrl.value) {
            // A candidate must never inherit the previous host's credentials.
            mediaVersion++
            _token.value = ""
            _baseUrl.value = normalized
        }
    }

    @Synchronized
    internal fun setConnection(url: String, token: String) {
        setBaseUrl(url)
        setToken(token)
    }

    @Synchronized
    fun setToken(token: String) {
        if (_token.value != token) {
            mediaVersion++
            _token.value = token
        }
    }

    fun getTokenSnapshot(): String = _token.value

    fun isInitialized(): Boolean = _baseUrl.value.isNotEmpty()

    fun getBaseUrl(): String = _baseUrl.value
}
