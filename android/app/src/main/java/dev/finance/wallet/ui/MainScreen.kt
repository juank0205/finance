package dev.finance.wallet.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.tooling.preview.Preview
import androidx.compose.ui.unit.dp
import dev.finance.wallet.capture.RawEvent
import dev.finance.wallet.capture.WALLET_PACKAGE
import dev.finance.wallet.upload.UploadStatus
import dev.finance.wallet.ui.theme.FinanceWalletTheme
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

private val timeFormat = DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM).withZone(ZoneId.systemDefault())

/** Upload state for the main screen. [target] is the ingest URL once setup.json was imported. */
data class UploadUi(
    val keyReady: Boolean,
    val target: String?,
    val pending: Int,
    val status: UploadStatus.State,
    val message: String?,
)

@Composable
fun MainScreen(
    accessGranted: Boolean,
    listenerConnected: Boolean,
    batteryExempt: Boolean,
    events: List<RawEvent>,
    appsSeen: Map<String, Int>,
    upload: UploadUi,
    onSaveCsr: () -> Unit,
    onImportSetup: () -> Unit,
    onUploadNow: () -> Unit,
    onGrantAccess: () -> Unit,
    onBatteryExempt: () -> Unit,
    onClear: () -> Unit,
    modifier: Modifier = Modifier,
) {
    var confirmClear by remember { mutableStateOf(false) }

    LazyColumn(
        modifier = modifier,
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        item {
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Setup", style = MaterialTheme.typography.titleMedium)
                    Check("Notification access", accessGranted, "Grant", onGrantAccess)
                    Check("Listener running", listenerConnected, null, null)
                    Check("Battery optimization off (optional)", batteryExempt, "Turn off", onBatteryExempt, optional = true)
                    Text(
                        "Only needed if payments go missing. On Samsung, also add this app to Settings → " +
                            "Battery → Background usage limits → Never auto sleeping apps.",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }

        item { UploadCard(upload, onSaveCsr, onImportSetup, onUploadNow) }

        item {
            Card(Modifier.fillMaxWidth()) {
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Text("Apps seen since the listener started", style = MaterialTheme.typography.titleMedium)
                    Text(
                        "Names only, nothing else is kept. Stored: $WALLET_PACKAGE.",
                        style = MaterialTheme.typography.bodySmall,
                    )
                    if (appsSeen.isEmpty()) Text("None yet")
                    appsSeen.entries.sortedByDescending { it.value }.forEach { (pkg, count) ->
                        Text("$pkg  ×$count", style = MaterialTheme.typography.bodyMedium)
                    }
                }
            }
        }

        item {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Text("Captured (${events.size})", style = MaterialTheme.typography.titleMedium)
                Spacer(Modifier.weight(1f))
                if (events.isNotEmpty()) TextButton(onClick = { confirmClear = true }) { Text("Clear") }
            }
        }

        if (events.isEmpty()) {
            item { Text("Nothing captured yet. Pay with Google Wallet to see the notification here.") }
        }
        items(events, key = { it.id }) { EventCard(it) }
    }

    if (confirmClear) {
        AlertDialog(
            onDismissRequest = { confirmClear = false },
            title = { Text("Delete captured notifications?") },
            text = { Text("Notifications not uploaded yet are lost; uploaded ones stay on the Pi.") },
            confirmButton = {
                TextButton(onClick = { confirmClear = false; onClear() }) { Text("Delete") }
            },
            dismissButton = { TextButton(onClick = { confirmClear = false }) { Text("Cancel") } },
        )
    }
}

@Composable
private fun Check(label: String, ok: Boolean, action: String?, onAction: (() -> Unit)?, optional: Boolean = false) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        val colors = MaterialTheme.colorScheme
        when {
            ok -> Text("✓", color = colors.primary)
            optional -> Text("–", color = colors.onSurfaceVariant)
            else -> Text("✗", color = colors.error)
        }
        Spacer(Modifier.width(8.dp))
        Text(label, Modifier.weight(1f))
        if (!ok && action != null && onAction != null) OutlinedButton(onClick = onAction) { Text(action) }
    }
}

@Composable
private fun UploadCard(upload: UploadUi, onSaveCsr: () -> Unit, onImportSetup: () -> Unit, onUploadNow: () -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Upload to the Pi", style = MaterialTheme.typography.titleMedium)
            Check("Client key in the Keystore", upload.keyReady, "Create", onSaveCsr)
            Check("Setup imported", upload.target != null, "Import", onImportSetup)
            upload.target?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
            Text("Queued: ${upload.pending}")
            upload.status.lastSuccessAt?.let { Text("Last upload: ${timeFormat.format(Instant.ofEpochMilli(it))}") }
            upload.status.lastError?.let {
                Text("Last error: $it", style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            }
            upload.message?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (upload.keyReady) OutlinedButton(onClick = onSaveCsr) { Text("Save CSR") }
                if (upload.keyReady) OutlinedButton(onClick = onImportSetup) { Text("Import setup") }
                if (upload.target != null) Button(onClick = onUploadNow) { Text("Upload now") }
            }
        }
    }
}

@Composable
private fun EventCard(event: RawEvent) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(timeFormat.format(Instant.ofEpochMilli(event.postedAt)), style = MaterialTheme.typography.labelMedium)
            if (event.title.isNotEmpty()) Text(event.title, style = MaterialTheme.typography.titleSmall)
            if (event.text.isNotEmpty()) Text(event.text)
            if (event.bigText.isNotEmpty() && event.bigText != event.text) Text(event.bigText)
            if (event.subText.isNotEmpty()) Text(event.subText, style = MaterialTheme.typography.bodySmall)
            val colors = MaterialTheme.colorScheme
            when {
                event.uploadedAt != null -> Text("✓ uploaded", style = MaterialTheme.typography.bodySmall, color = colors.primary)
                event.uploadError != null ->
                    Text("✗ refused: ${event.uploadError}", style = MaterialTheme.typography.bodySmall, color = colors.error)
                else -> Text("queued", style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            }
            Text(
                "${event.packageName} · channel ${event.channelId.ifEmpty { "-" }}",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}

@Preview(showBackground = true)
@Composable
private fun MainScreenPreview() {
    FinanceWalletTheme {
        MainScreen(
            accessGranted = true,
            listenerConnected = true,
            batteryExempt = false,
            events = listOf(
                RawEvent.of(
                    WALLET_PACKAGE, "0|key", "payments", 1_764_000_000_000,
                    "Carrefour", "€12.50 with Visa ••0392", "", "", 1_764_000_000_000,
                ),
            ),
            appsSeen = mapOf(WALLET_PACKAGE to 1, "com.whatsapp" to 7),
            upload = UploadUi(true, "https://192.168.1.50:8443/v1/events", 1, UploadStatus.State(), null),
            onSaveCsr = {},
            onImportSetup = {},
            onUploadNow = {},
            onGrantAccess = {},
            onBatteryExempt = {},
            onClear = {},
        )
    }
}
