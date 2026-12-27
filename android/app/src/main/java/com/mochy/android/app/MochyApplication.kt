package com.mochy.android.app

import android.app.Application

/**
 * Android process entry point owning the singleton L4 [AppContainer] and starting its
 * reactive cross-store lifecycle wiring.
 */
class MochyApplication : Application() {
    lateinit var container: AppContainer
        private set

    override fun onCreate() {
        super.onCreate()
        container = AppContainer(context = applicationContext)
        container.start()
    }
}
