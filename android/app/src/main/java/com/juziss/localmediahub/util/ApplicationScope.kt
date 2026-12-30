package com.juziss.localmediahub.util

import javax.inject.Qualifier

/** Identifies the process-wide coroutine scope, independent of its Hilt provider. */
@Qualifier
@Retention(AnnotationRetention.BINARY)
annotation class ApplicationScope
