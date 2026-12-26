import request, { handleUnauthorized } from '@/utils/request'
import { consumeSSEStream, isAbortError } from '@/utils/sse'

export type AgentAPIFormat = 'anthropic' | 'openai_chat' | 'openai_responses'
export type ThinkingEffort = 'low' | 'medium' | 'high' | 'xhigh'

export interface AgentConfig {
    api_url: string
    api_key: string
    api_format: AgentAPIFormat
    model: string
    enabled: boolean
    thinking: boolean
    thinking_effort: ThinkingEffort
}

export function getAgentConfig() {
    return request.get<AgentConfig>('/settings/agent')
}

export function saveAgentConfig(data: AgentConfig) {
    return request.post('/settings/agent', data)
}

export function listAgentModels(data: { api_url: string; api_format: string; api_key: string }) {
    return request.post<{ models: string[] }>('/settings/agent/models', data)
}

export function testAgentConnection(data: Pick<AgentConfig, 'api_url' | 'api_format' | 'api_key' | 'model'>) {
    return request.post<{ reply: string }>('/settings/agent/test', data, { timeout: 60000 })
}

// 后端 SSE 事件协议（见 backend/service/agent/confirm.go ChatEvent）
export interface AgentChatEvent {
    type: 'chunk' | 'confirm' | 'error'
    text?: string
    id?: string
    command?: string
    summary?: string
}

export type AgentStreamEvent = AgentChatEvent | { type: 'done' }

/** Parses one SSE data payload into a structured agent event; malformed frames are ignored. */
export function parseAgentStreamData(data: string): AgentStreamEvent | null {
    if (data === '[DONE]') return { type: 'done' }
    try {
        const parsed = JSON.parse(data) as Partial<AgentChatEvent> & { type?: string }
        if (
            parsed &&
            (parsed.type === 'chunk' || parsed.type === 'confirm' || parsed.type === 'error')
        ) {
            return parsed as AgentChatEvent
        }
    } catch {
        // ignore malformed event and keep the stream alive
    }
    return null
}

/** Shared structured SSE consumer used by chat and read-only diagnosis. */
export async function consumeAgentStream(
    body: ReadableStream<Uint8Array>,
    onEvent: (event: AgentChatEvent) => void,
    signal?: AbortSignal,
): Promise<void> {
    await consumeSSEStream(
        body,
        ({ data }, stop) => {
            const event = parseAgentStreamData(data)
            if (!event) return
            if (event.type === 'done') {
                stop()
                return
            }
            onEvent(event)
        },
        signal,
    )
}

export type AgentConfigStatus = 'ready' | 'disabled' | 'incomplete' | 'error'

export interface AgentConfigCheckResult {
    status: AgentConfigStatus
    unauthorized: boolean
}

/** Reads agent configuration status with explicit outcomes (network failure is `error`, never `ready`). */
export async function checkAgentConfig(options: { signal?: AbortSignal } = {}): Promise<AgentConfigCheckResult> {
    try {
        const response = await fetch('/api/settings/agent', {
            signal: options.signal,
            credentials: 'same-origin',
        })
        if (response.status === 401) {
            handleUnauthorized()
            return { status: 'error', unauthorized: true }
        }
        if (!response.ok) {
            return { status: 'error', unauthorized: false }
        }
        const cfg = (await response.json()) as {
            enabled?: boolean
            api_url?: string
            api_key?: string
            model?: string
        }
        if (!cfg.enabled) {
            return { status: 'disabled', unauthorized: false }
        }
        if (!cfg.api_url?.trim() || !cfg.api_key?.trim() || !cfg.model?.trim()) {
            return { status: 'incomplete', unauthorized: false }
        }
        return { status: 'ready', unauthorized: false }
    } catch (error) {
        if (isAbortError(error) || options.signal?.aborted) throw error
        return { status: 'error', unauthorized: false }
    }
}

export class AgentUnauthorizedError extends Error {
    readonly status = 401
    readonly handled = true

    constructor() {
        super('Unauthorized')
        this.name = 'AgentUnauthorizedError'
    }
}

export function isUnauthorizedError(error: unknown): boolean {
    if (!error || typeof error !== 'object') return false
    const candidate = error as {
        status?: number
        handled?: boolean
        response?: { status?: number }
    }
    return candidate.handled === true || candidate.status === 401 || candidate.response?.status === 401
}

async function readResponseError(response: Response): Promise<string> {
    const text = await response.text().catch(() => '')
    if (!text) return `HTTP ${response.status}`
    try {
        const parsed = JSON.parse(text) as { error?: string; message?: string }
        return parsed.error || parsed.message || text
    } catch {
        return text
    }
}

export interface ComposeGeneratePayload {
    prompt: string
    existing_yaml?: string
    existing_env?: string
    language?: string
}

export interface ComposeGenerateResult {
    yaml: string
    env: string
    summary: string
}

function readComposeGenerateError(error: unknown): string {
    if (error && typeof error === 'object') {
        const data = (error as { response?: { data?: unknown } }).response?.data
        if (typeof data === 'string' && data.trim()) return data.trim()
        if (data && typeof data === 'object') {
            const record = data as { error?: unknown; message?: unknown }
            if (typeof record.error === 'string' && record.error.trim()) return record.error.trim()
            if (typeof record.message === 'string' && record.message.trim()) return record.message.trim()
        }
    }
    if (error instanceof Error && error.message.trim()) return error.message.trim()
    return 'compose generation failed'
}

/** Generates Compose drafts through the read-only agent endpoint. */
export async function generateComposeConfig(
    payload: ComposeGeneratePayload,
    signal?: AbortSignal,
): Promise<ComposeGenerateResult> {
    try {
        const response = await request.post<ComposeGenerateResult>('/agent/generate-compose', payload, {
            timeout: 95000,
            signal,
            suppressErrorMessage: true,
        })
        return response.data
    } catch (error) {
        if (signal?.aborted || isAbortError(error)) throw error
        if (isUnauthorizedError(error)) {
            handleUnauthorized()
            throw new AgentUnauthorizedError()
        }
        throw new Error(readComposeGenerateError(error))
    }
}

export interface DiagnosisStreamRequest {
    message: string
    node_id: string
}

export interface DiagnosisStreamOptions {
    signal: AbortSignal
    onChunk: (text: string) => void
}

/** Streams a single read-only diagnosis reply. Confirmation events are deliberately ignored. */
export async function streamDiagnosis(
    payload: DiagnosisStreamRequest,
    options: DiagnosisStreamOptions,
): Promise<void> {
    const response = await fetch('/api/agent/diagnose', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ message: payload.message, node_id: payload.node_id }),
        credentials: 'same-origin',
        signal: options.signal,
    })

    if (response.status === 401) {
        handleUnauthorized()
        throw new AgentUnauthorizedError()
    }
    if (!response.ok) {
        throw new Error(await readResponseError(response))
    }
    if (!response.body) {
        throw new Error('Response body is null')
    }

    let receivedDone = false
    let receivedChunk = false
    await consumeSSEStream(
        response.body,
        ({ data }, stop) => {
            const event = parseAgentStreamData(data)
            if (!event) return
            if (event.type === 'done') {
                receivedDone = true
                stop()
                return
            }
            if (event.type === 'chunk' && event.text) {
                receivedChunk = true
                options.onChunk(event.text)
            } else if (event.type === 'error') {
                throw new Error(event.text || 'diagnosis failed')
            }
            // confirm events are ignored: diagnosis is strictly read-only.
        },
        options.signal,
    )
    options.signal.throwIfAborted()
    if (!receivedChunk) throw new Error('empty diagnosis response')
    if (!receivedDone) throw new Error('diagnosis stream incomplete')
}
