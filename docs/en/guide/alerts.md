# Real-Time Container Alerts

Rabbit Panel monitors Docker container events across **Master and all connected Worker nodes** in real time, pushing alerts to WeChat via Showdoc and storing a searchable history in SQLite.

## How It Works

- **Master**: Subscribes directly to local Docker `events` with exponential backoff reconnect and graceful shutdown.
- **Workers**: Watch local Docker `events` and forward container anomalies to Master (`POST /api/nodes/events`) using v2 HMAC node authentication. Configure notification rules **once on Master** for the entire cluster.
- **Noise & False-Positive Reduction**:
  - Clean exits (`exitCode == 0`) do not trigger non-zero exit alerts.
  - Intentional `stop` / `restart` / `remove` actions triggered from the panel are marked so containers killed with `137` don't false-alarm.
  - `oom` + `die(137)` within 15 seconds merge into a single **OOM Exit** alert.
  - Fast crash-loop restarts (`< 5s`) will not spam false "Recovered" notifications.

## Supported Rules

Configure under **User Menu → Notify Binding** (`/settings/notify`):

| Rule | Trigger |
| --- | --- |
| **Non-zero Exit** | Container dies with `exitCode != 0` or `OOMKilled` |
| **Health Check Failed** | Docker `HEALTHCHECK` transitions to `unhealthy` |
| **Restart Loop** | 3+ exits within a 5-minute sliding window |
| **Recovery Notification** | Fires when a previously alerted container becomes `healthy` or restarts cleanly |
| **Cooldown (1–1440 min)** | Suppresses duplicate alerts per `(node/container, event_type)` during the cooldown window |

## Alert History

The bottom of the **Notify Binding** page displays the live **Alert History** (retaining the latest 500 records in SQLite), showing event badges, delivery status (`Sent` / `Failed` + error message), node/container info, and timestamps, with refresh and clear actions.
