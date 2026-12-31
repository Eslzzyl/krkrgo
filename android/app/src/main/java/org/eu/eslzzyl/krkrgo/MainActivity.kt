package org.eu.eslzzyl.krkrgo

import android.app.Activity
import android.content.Intent
import android.content.pm.ActivityInfo
import android.net.Uri
import android.os.Bundle
import android.widget.Toast
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.viewModels
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.remember
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import java.io.File
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.eu.eslzzyl.krkrgo.bridge.GameHost
import org.eu.eslzzyl.krkrgo.catalog.PersistentProjectCatalog
import org.eu.eslzzyl.krkrgo.catalog.ProjectImporter
import org.eu.eslzzyl.krkrgo.ui.GameScreen
import org.eu.eslzzyl.krkrgo.ui.KrkrgoTheme
import org.eu.eslzzyl.krkrgo.ui.LauncherScreen

class MainActivity : ComponentActivity() {
    private val gameHost by viewModels<GameHost>()

    private fun setLauncherOrientation() {
        requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
    }

    private fun setGameOrientation() {
        requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                while (true) {
                    gameHost.closeIfExitRequested()
                    delay(100)
                }
            }
        }
        setContent {
            KrkrgoTheme {
                val context = LocalContext.current
                val catalog = remember { PersistentProjectCatalog(context.applicationContext) }
                val coroutineScope = rememberCoroutineScope()
                var selectedProjectId by remember { mutableStateOf<String?>(null) }
                var operationError by remember { mutableStateOf<String?>(null) }
                var isImporting by remember { mutableStateOf(false) }
                val activeProject = gameHost.activeProject

                LaunchedEffect(activeProject) {
                    if (activeProject != null) {
                        selectedProjectId = activeProject.id
                        setGameOrientation()
                        if (gameHost.usesPrivateSaves) {
                            Toast.makeText(context, R.string.project_private_saves, Toast.LENGTH_LONG).show()
                        }
                    } else {
                        setLauncherOrientation()
                    }
                }
                val projectPicker = rememberLauncherForActivityResult(
                    contract = ActivityResultContracts.StartActivityForResult(),
                ) { result ->
                    val selection = result.data
                    val uri = selection?.data
                    if (result.resultCode == Activity.RESULT_OK && selection != null && uri != null) {
                        val granted = selection.flags and
                            (Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
                        try {
                            require((granted and Intent.FLAG_GRANT_READ_URI_PERMISSION) != 0) {
                                getString(R.string.error_project_permission)
                            }
                            contentResolver.takePersistableUriPermission(uri, granted)
                        } catch (_: SecurityException) {
                            operationError = getString(R.string.error_project_permission)
                            return@rememberLauncherForActivityResult
                        } catch (error: IllegalArgumentException) {
                            operationError = error.message ?: getString(R.string.error_project_permission)
                            return@rememberLauncherForActivityResult
                        }
                        isImporting = true
                        coroutineScope.launch {
                            val imported = withContext(Dispatchers.IO) {
                                ProjectImporter(context.applicationContext).import(uri)
                            }
                            imported
                                .onSuccess { project -> catalog.add(project.name, project.uri.toString()) }
                                .onFailure { error ->
                                    operationError = error.message
                                        ?: context.getString(R.string.error_unable_import_project)
                                }
                            isImporting = false
                        }
                    }
                }

                if (activeProject != null) {
                    GameScreen()
                } else {
                    LauncherScreen(
                        catalog = catalog,
                        selectedProjectId = selectedProjectId,
                        operationError = operationError ?: gameHost.launchError,
                        onDismissOperationError = {
                            operationError = null
                            gameHost.dismissLaunchError()
                        },
                        isImporting = isImporting,
                        isLaunching = gameHost.isLaunching,
                        onAddProject = {
                            projectPicker.launch(Intent(Intent.ACTION_OPEN_DOCUMENT_TREE).addFlags(
                                Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION or
                                    Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION or Intent.FLAG_GRANT_PREFIX_URI_PERMISSION,
                            ))
                        },
                        onLaunch = { project ->
                            val uri = Uri.parse(project.uri)
                            val permission = contentResolver.persistedUriPermissions.firstOrNull { it.uri == uri }
                            if (permission?.isReadPermission != true) {
                                operationError = getString(R.string.error_project_permission)
                            } else {
                                val privateSaves = File(filesDir, "saves/${project.id}")
                                val saveDir = if (permission.isWritePermission && !privateSaves.isDirectory) ""
                                    else privateSaves.absolutePath
                                gameHost.open(context.applicationContext, project, saveDir)
                            }
                        },
                    )
                }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        gameHost.resume()
        gameHost.closeIfExitRequested()
    }

    override fun onStop() {
        gameHost.pause()
        super.onStop()
    }

    override fun onDestroy() {
        if (isFinishing) {
            gameHost.close()
        }
        super.onDestroy()
    }
}
