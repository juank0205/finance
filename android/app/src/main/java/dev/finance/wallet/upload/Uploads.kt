package dev.finance.wallet.upload

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import androidx.work.Constraints
import androidx.work.CoroutineWorker
import androidx.work.ExistingPeriodicWorkPolicy
import androidx.work.ExistingWorkPolicy
import androidx.work.NetworkType
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.PeriodicWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import dev.finance.wallet.WalletApp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import java.util.concurrent.TimeUnit

/**
 * Upload scheduling, home Wi-Fi only. The Pi has a LAN address, so it answers only at home; elsewhere
 * an attempt simply finds nothing (and the pinned server certificate keeps any other host from
 * receiving an event). Events stay queued in Room until the Pi accepts them, however long that takes.
 *
 * Runs are triggered by: a new capture, joining any Wi-Fi (see [watchWifi]), "Upload now", and every
 * 15 minutes while on Wi-Fi. A failed run is not retried with backoff, which could hold the queue for
 * hours after coming home; the next trigger tries again.
 */
object Uploads {
    // Any Wi-Fi, even one without internet: the Pi is on the LAN.
    private val wifi: NetworkRequest = NetworkRequest.Builder()
        .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
        .removeCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
        .build()

    private val onWifi = Constraints.Builder().setRequiredNetworkRequest(wifi, NetworkType.UNMETERED).build()

    /**
     * Runs the queue soon. Appending keeps an event stored during a run from waiting for the next one;
     * [now] ("Upload now") replaces a queued run instead. Cutting a run short is safe: an event sent but
     * not yet marked is sent again and the Pi answers "duplicate".
     */
    fun kick(context: Context, now: Boolean = false) {
        val request = OneTimeWorkRequestBuilder<UploadWorker>().setConstraints(onWifi).build()
        val policy = if (now) ExistingWorkPolicy.REPLACE else ExistingWorkPolicy.APPEND_OR_REPLACE
        WorkManager.getInstance(context).enqueueUniqueWork("upload", policy, request)
    }

    /** A safety net in case a kick was lost (the app was killed mid-run, the phone rebooted). */
    fun schedulePeriodic(context: Context) {
        val request = PeriodicWorkRequestBuilder<UploadWorker>(15, TimeUnit.MINUTES).setConstraints(onWifi).build()
        WorkManager.getInstance(context)
            .enqueueUniquePeriodicWork("upload-periodic", ExistingPeriodicWorkPolicy.UPDATE, request)
    }

    /**
     * Uploads as soon as the phone joins a Wi-Fi network, so coming home empties the queue within
     * seconds. The callback lives as long as the process, which the notification listener keeps alive.
     */
    fun watchWifi(context: Context) {
        context.getSystemService(ConnectivityManager::class.java).registerNetworkCallback(
            wifi,
            object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) = kick(context)
            },
        )
    }
}

/** The last result, for the main screen. In memory: a fresh start shows nothing until the next run. */
object UploadStatus {
    data class State(val lastSuccessAt: Long? = null, val lastError: String? = null, val lastErrorAt: Long? = null)

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state.asStateFlow()

    fun succeeded(at: Long) {
        _state.value = State(lastSuccessAt = at)
    }

    fun failed(reason: String, at: Long) {
        _state.value = _state.value.copy(lastError = reason, lastErrorAt = at)
    }
}

class UploadWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    override suspend fun doWork(): Result {
        val app = applicationContext as WalletApp
        val setup = SetupStore.load(app) ?: return Result.success() // not set up yet; events wait
        val key = Keys.clientPrivateKey()
        val hmac = Keys.hmacKey()
        if (key == null || hmac == null) {
            UploadStatus.failed("keys missing: create the key and import setup.json again", System.currentTimeMillis())
            return Result.success()
        }
        val client = IngestClient(setup, key, hmac)
        val dao = app.db.rawEvents()
        // The Wi-Fi network that met the constraint. Sending through it matters when Android keeps
        // mobile data as the default network (Wi-Fi without internet): the Pi is only on the Wi-Fi.
        val wifiNetwork: Network? = network

        while (true) {
            val batch = dao.pendingUpload(BATCH)
            if (batch.isEmpty()) break
            for (event in batch) {
                when (val outcome = withContext(Dispatchers.IO) { client.send(event, wifiNetwork) }) {
                    Outcome.Accepted -> dao.markUploaded(event.id, System.currentTimeMillis())
                    is Outcome.Rejected -> dao.markRejected(event.id, outcome.reason)
                    is Outcome.Retry -> {
                        UploadStatus.failed(outcome.reason, System.currentTimeMillis())
                        return Result.success() // the next trigger tries again; see Uploads
                    }
                }
            }
        }
        UploadStatus.succeeded(System.currentTimeMillis())
        return Result.success()
    }

    private companion object {
        const val BATCH = 50
    }
}
