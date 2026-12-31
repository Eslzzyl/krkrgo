package org.eu.eslzzyl.krkrgo.bridge

import android.content.Context
import android.net.Uri
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.eu.eslzzyl.krkrgo.R
import org.eu.eslzzyl.krkrgo.mobile.krkrgo.Krkrgo
import org.eu.eslzzyl.krkrgo.catalog.ProjectEntry
import org.eu.eslzzyl.krkrgo.storage.ContentUriStorage

class GameHost : ViewModel() {
    var activeProject by mutableStateOf<ProjectEntry?>(null)
        private set
    var isLaunching by mutableStateOf(false)
        private set
    var launchError by mutableStateOf<String?>(null)
        private set
    var usesPrivateSaves = false
        private set

    private var foreground = false
    @Volatile private var disposed = false
    @Volatile private var activeStorage: ContentUriStorage? = null

    fun open(context: Context, project: ProjectEntry, saveDir: String) {
        if (isLaunching || activeProject != null) return
        isLaunching = true
        viewModelScope.launch {
            val result = withContext(Dispatchers.IO) {
                runCatching {
                    synchronized(runtimeLock) {
                        if (disposed) return@synchronized
                        val storage = ContentUriStorage(context, Uri.parse(project.uri))
                        try {
                            Krkrgo.openGameWithContentURI(project.uri, storage, saveDir)
                        } catch (error: Exception) {
                            storage.close()
                            throw error
                        }
                        runtimeOwner = this@GameHost
                        activeStorage = storage
                        if (disposed) closeStorage()
                        Unit
                    }
                }
            }
            result.onSuccess {
                usesPrivateSaves = saveDir.isNotEmpty()
                activeProject = project
                if (foreground) Krkrgo.resumeGame()
            }.onFailure { error ->
                launchError = when (error) {
                    is SecurityException -> context.getString(R.string.error_project_permission)
                    else -> error.message ?: context.getString(R.string.error_unable_launch_project)
                }
            }
            isLaunching = false
        }
    }

    fun dismissLaunchError() {
        launchError = null
    }

    fun pause() {
        foreground = false
        if (activeProject != null) Krkrgo.pauseGame()
    }

    fun resume() {
        foreground = true
        if (activeProject != null && !Krkrgo.gameExitRequested()) Krkrgo.resumeGame()
    }

    fun closeIfExitRequested() {
        if (activeProject != null && Krkrgo.gameExitRequested()) close()
    }

    private fun closeStorage() {
        if (runtimeOwner === this) {
            Krkrgo.closeGame()
            runtimeOwner = null
        }
        activeStorage?.close()
        activeStorage = null
    }

    fun close() {
        if (activeStorage != null) synchronized(runtimeLock) { closeStorage() }
        activeProject = null
    }

    override fun onCleared() {
        disposed = true
        close()
        super.onCleared()
    }

    private companion object {
        val runtimeLock = Any()
        var runtimeOwner: GameHost? = null
    }
}
