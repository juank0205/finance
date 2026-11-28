package dev.finance.wallet

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.ComponentName
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Scaffold
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.core.app.NotificationManagerCompat
import androidx.core.net.toUri
import dev.finance.wallet.capture.Diagnostics
import dev.finance.wallet.capture.WalletListenerService
import dev.finance.wallet.ui.MainScreen
import dev.finance.wallet.ui.UploadUi
import dev.finance.wallet.upload.Keys
import dev.finance.wallet.upload.SetupStore
import dev.finance.wallet.upload.UploadStatus
import dev.finance.wallet.upload.Uploads
import dev.finance.wallet.ui.theme.FinanceWalletTheme
import kotlinx.coroutines.launch

class MainActivity : ComponentActivity() {
    // Both are settings the user changes outside the app, so they are read again on every resume.
    private var accessGranted by mutableStateOf(false)
    private var batteryExempt by mutableStateOf(false)
    private var keyReady by mutableStateOf(false)
    private var uploadTarget by mutableStateOf<String?>(null)
    private var uploadMessage by mutableStateOf<String?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val app = application as WalletApp
        setContent {
            FinanceWalletTheme {
                val events by app.db.rawEvents().observeRecent().collectAsState(initial = emptyList())
                val connected by Diagnostics.connected.collectAsState()
                val appsSeen by Diagnostics.appsSeen.collectAsState()
                val pending by app.db.rawEvents().observePendingCount().collectAsState(initial = 0)
                val status by UploadStatus.state.collectAsState()
                Scaffold(modifier = Modifier.fillMaxSize()) { innerPadding ->
                    MainScreen(
                        accessGranted = accessGranted,
                        listenerConnected = connected,
                        batteryExempt = batteryExempt,
                        events = events,
                        appsSeen = appsSeen,
                        upload = UploadUi(keyReady, uploadTarget, pending, status, uploadMessage),
                        onSaveCsr = ::saveCsr,
                        onImportSetup = ::importSetup,
                        onUploadNow = { Uploads.kick(app, now = true) },
                        onGrantAccess = ::openAccessSettings,
                        onBatteryExempt = ::requestBatteryExemption,
                        onClear = { app.scope.launch { app.db.rawEvents().deleteAll() } },
                        modifier = Modifier.padding(innerPadding),
                    )
                }
            }
        }
    }

    override fun onResume() {
        super.onResume()
        accessGranted = packageName in NotificationManagerCompat.getEnabledListenerPackages(this)
        batteryExempt = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName)
        val app = application as WalletApp
        app.scope.launch {
            keyReady = Keys.clientPublicKey() != null
            uploadTarget = runCatching { SetupStore.load(app) }.getOrNull()?.url?.toString()
        }
    }

    // Keystore work runs off the main thread; Compose state may be written from any thread.
    private fun saveCsr() {
        val app = application as WalletApp
        app.scope.launch {
            uploadMessage = runCatching { SetupStore.writeCsr(app) }.fold(
                onSuccess = { "CSR saved. On the PC: adb pull ${it.absolutePath}" },
                onFailure = { "Could not create the key: ${it.message}" },
            )
            keyReady = Keys.clientPublicKey() != null
        }
    }

    private fun importSetup() {
        val app = application as WalletApp
        app.scope.launch {
            uploadMessage = runCatching { SetupStore.importDropped(app) }.fold(
                onSuccess = {
                    uploadTarget = it.url.toString()
                    Uploads.kick(app)
                    "Setup imported; setup.json deleted."
                },
                onFailure = { "Import failed: ${it.message}" },
            )
        }
    }

    private fun openAccessSettings() {
        val component = ComponentName(this, WalletListenerService::class.java).flattenToString()
        val detail = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            Intent(Settings.ACTION_NOTIFICATION_LISTENER_DETAIL_SETTINGS)
                .putExtra(Settings.EXTRA_NOTIFICATION_LISTENER_COMPONENT_NAME, component)
        } else {
            null
        }
        try {
            startActivity(detail ?: Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))
        } catch (_: ActivityNotFoundException) {
            // Some phone makers drop the per-app screen; the list of listeners always exists.
            startActivity(Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))
        }
    }

    // The app is never published on Google Play, whose policy limits this direct request.
    @SuppressLint("BatteryLife")
    private fun requestBatteryExemption() {
        startActivity(Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, "package:$packageName".toUri()))
    }
}
