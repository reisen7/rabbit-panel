# AI Assistant & WeChat Integration

Rabbit Panel includes an AI operations assistant accessible via the floating widget, full-page chat view, and optional WeChat QR login.

## Built-In Provider Presets

Open **Agent Settings** to auto-fill API URLs, formats, and default models for:

- **OpenAI** (Chat Completions / Responses)
- **Anthropic** (Claude Messages)
- **Google Gemini**
- **xAI Grok**
- **DeepSeek**
- **Zhipu GLM**
- Any OpenAI- or Anthropic-compatible custom endpoint

## Safety Guardrails

To prevent accidental changes or indirect prompt injection from untrusted container logs:

1. **Interactive Confirmation Required**: Container creation, start/stop/restart/remove, image pulls, and Compose lifecycle actions require explicit confirmation inside the web UI (displaying target node and summary, expiring after 5 minutes).
2. **Restricted Non-Interactive Channels**: On WeChat, destructive/mutating tools are automatically blocked and redirected to the web panel.
3. **Host Escape Protections**: Host bind mounts, `--privileged`, `--network=host`, and Compose path traversal are rejected by default, and tool outputs are wrapped in untrusted data boundaries.

## WeChat Remote Operations

In **Agent Settings → WeChat Connection**:

1. Generate a login QR code and scan with WeChat.
2. Credentials are saved locally in `data/wechat.json` (`0600`) and automatically restored across restarts.
3. Only messages from the bound WeChat account are accepted; all other senders are ignored.
