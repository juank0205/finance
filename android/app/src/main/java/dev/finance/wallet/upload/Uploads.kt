package dev.finance.wallet.upload

import android.content.Context
import androidx.work.BackoffPolicy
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

/** Upload scheduling. Events stay queued in Room until the Pi accepts them, however long that takes. */
object Uploads {
    private val network = Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build()

    /**
     * Runs the queue soon. Appending keeps an event stored during a run from waiting for the next one;
     * [now] (the "Upload now" button) instead replaces a run waiting out its retry backoff. Cutting a run
     * short is safe: an event sent but not yet marked is sent again and the Pi answers "duplicate".
     */
    fun kick(context: Context, now: Boolean = false) {
        val request = OneTimeWorkRequestBuilder<UploadWorker>()
            .setConstraints(network)
            .setBackoffCriteria(BackoffPolicy.EXPONENTIAL, 30, TimeUnit.SECONDS)
            .build()
        val policy = if (now) ExistingWorkPolicy.REPLACE else ExistingWorkPolicy.APPEND_OR_REPLACE
        WorkManager.getInstance(context).enqueueUniqueWork("upload", policy, request)
    }

    /** A safety net in case a kick was lost (the app was killed mid-run, the phone rebooted). */
    fun schedulePeriodic(context: Context) {
        val request = PeriodicWorkRequestBuilder<UploadWorker>(15, TimeUnit.MINUTES).setConstraints(network).build()
        WorkManager.getInstance(context)
            .enqueueUniquePeriodicWork("upload-periodic", ExistingPeriodicWorkPolicy.KEEP, request)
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

        while (true) {
            val batch = dao.pendingUpload(BATCH)
            if (batch.isEmpty()) break
            for (event in batch) {
                when (val outcome = withContext(Dispatchers.IO) { client.send(event) }) {
                    Outcome.Accepted -> dao.markUploaded(event.id, System.currentTimeMillis())
                    is Outcome.Rejected -> dao.markRejected(event.id, outcome.reason)
                    is Outcome.Retry -> {
                        UploadStatus.failed(outcome.reason, System.currentTimeMillis())
                        return Result.retry()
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
