# Container Operations & Diagnosis

Rabbit Panel brings a complete container operations toolkit to the Containers page and Dashboard—live Logs Pro, read-only AI diagnosis, configuration export, batch actions, and local health insights across the current node and all-nodes views.

## Container Logs Pro

Open **Logs** from any container (the same viewer also powers Compose action logs and container creation streams):

- **ANSI 16/256/RGB & semantic highlighting**: renders common ANSI colors, 256-color, and true-color output, and highlights plain-text ERROR / WARN entries semantically. Highlighting is XSS-safe and never executes HTML or scripts found in logs.
- **Level filter pills**: **All / Error / Warn+** pills include full-buffer error and warning counts, while search shows a live `shown/total` line counter.
- **Timestamp toggle**: check **Timestamps** to refetch logs with Docker timestamps; older Workers fall back automatically.
- **Fullscreen & search**: switch the log dialog to fullscreen for long output, with cross-chunk search, live streaming, auto-scroll, and clear available together.
- **Export `.log`**: **Export .log** downloads the currently filtered lines as plain text with ANSI escape codes stripped, ready for offline debugging or sharing.
- **One-click AI diagnosis**: the **AI Diagnose** button in the footer starts a read-only analysis described below.

::: tip Low-memory streaming
Logs are streamed line by line through Docker instead of loading `tail=all` in one shot, so large or live logs do not exhaust panel memory.
:::

## One-Click Read-Only AI Diagnosis

Click **AI Diagnose** in the **Container Logs dialog** or **Alert History** to launch a read-only troubleshooting analysis:

- **Read-only, single LLM call**: uses the dedicated `POST /api/agent/diagnose` endpoint with one prompt and a streamed reply. It executes no tools or commands, makes no container changes, does not read or write chat history, and performs no extra Docker operations for diagnosis.
- **Minimal whitelisted context**: the frontend only collects target-related whitelisted fields (container summary, state, logs, or alert summary), redacts them client-side, and the server verifies redaction again and rejects payloads that still contain suspected secrets.
- **Strict redaction**: hides JWTs, PEM private keys, cloud / GitHub / Slack tokens, `Authorization` / `Cookie` headers, URL credentials, and values whose keys contain `password`, `token`, `secret`, `key`, and similar sensitive segments.
- **Structured answer**: responds with **possible root causes**, **key evidence**, and **troubleshooting & fix suggestions**, separating confirmed facts from hypotheses and marking destructive actions that need human confirmation.
- **Cancellable & exclusive**: cancel from the floating panel while streaming; diagnosis shares the agent busy lock so concurrent requests do not compete for the model connection.

::: warning Prerequisite
Enable the AI assistant under **Agent Settings** and save a valid API URL, API key, and model name first; otherwise the panel reports an incomplete configuration.
:::

## Export Container Config

Choose **Export Config** from the container actions menu to turn a running container back into a reusable deployment definition:

- **Compose / `docker run` views**: switch between generated `docker-compose.yml` and POSIX-escaped `docker run` output, then copy or download it.
- **Sensitive values masked by default**: **Mask sensitive values** is enabled by default, replacing secret-like environment values with placeholders and showing how many were hidden; turn it off only when plaintext output is required.
- **Warning & limitation hints**: explicit warnings cover mount types that cannot be fully expressed, health checks, external networks or volumes, `--rm` containers, multi-network attachments, and similar differences.
- **Save as Compose project**: the Compose view can **Save** to the current target node. After confirming a project name it atomically and exclusively creates `compose_projects/<name>/docker-compose.yml`; if a project with that name already exists the API returns `409 compose_project_exists` and never overwrites existing files. Both masked and unmasked saves require confirmation.

## Multi-Select Batch Container Operations

The Containers page works in both **Current Node** and **All Nodes** views with per-row and page-level checkboxes. Selected containers show a sticky batch action bar:

- Batch **Start / Stop / Restart / Remove** with state-based preflight filtering and confirmations (removing running containers shows an extra warning).
- The backend runs actions sequentially with a concurrency bound of 4 and re-inspects the full container ID before stop, restart, or remove to prevent mistakes during concurrent recreation.
- **Panel self-protection**: selecting Rabbit Panel's own container is rejected with `409 panel_container_protected` so the panel cannot be batch-stopped.
- **Per-container results**: results list **Succeeded / Failed / Skipped** with reasons; expand details to verify and retry. The batch entry stays locked while an operation is running.

## Dashboard Insights & Health Audit

The Dashboard adds two locally computed cards that need no extra components:

### Top 5 Resource Containers

- Shows the five running containers with the highest CPU or memory usage on the current node, with a **CPU / Memory** toggle and manual refresh.
- Backed by a fixed 4-worker pool, a 5-second TTL cache, and a hard container scan cap to keep large hosts responsive.
- Click a container name to jump directly to its logs.

### Security & Resource Audit

- Click **Run Audit** to execute deterministic pure-rule checks locally (**zero LLM calls, zero external requests**), graded as High / Medium / Info with the scanned container count.
- Checks cover sensitive database/cache ports exposed publicly, `--privileged` containers, missing memory limits, abnormal container states (OOM / unhealthy / restart loop / non-zero exit), dangling images, unused volumes, and stopped containers that can be pruned.
- Each finding links via **Inspect** to the relevant container logs, images, or volumes; a clean report shows a healthy state.
