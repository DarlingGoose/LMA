<script setup lang="ts">
import {
    computed,
    nextTick,
    onMounted,
    onUnmounted,
    reactive,
    ref,
    watch,
} from "vue";
import {
    resolveWidgetLifecycle,
    isEmptyWidgetData,
} from "~/utils/widgetLifecycle";
import {
    widgetParameterDefaults,
    widgetParameterErrors,
} from "~/utils/widgetParameters";
import type {
    WidgetParameterSelector,
    WidgetSelectorResponse,
} from "~/types/widgets";
import {
    createWidgetPlayback,
    type WidgetPlaybackLoader,
} from "~/utils/widgetPlayback";
import { extractApiError, useApi } from "~/composables/useApi";
import type {
    WidgetContext,
    WidgetDefinition,
    WidgetSource,
    WidgetPlaybackEvent,
} from "~/types/widgets";
import {
    resolveWidgetArguments,
    safeWidgetLink,
    safeWidgetRoute,
} from "~/types/widgets";
import {
    acquireWidgetSubscription,
    type WidgetEnvelope,
} from "~/utils/widgetSubscriptions";

const props = defineProps<{
    instanceId?: string;
    connectorId: string;
    pluginId: string;
    definition: WidgetDefinition;
    parameters?: Record<string, unknown>;
    mode?: "live" | "snapshot";
    size?: "compact" | "normal" | "wide";
    snapshot?: Record<string, { data: unknown; timestamp: string }>;
    canvasDocument?: {
        content: string;
        language: string;
        title: string;
    } | null;
    hostActionsOnly?: boolean;
    authorizationId?: string;
    refreshGeneration?: number;
}>();
const api = useApi();
const root = ref<HTMLElement | null>(null);
const visible = ref(false);
const data = reactive<Record<string, unknown>>({});
const state = reactive<Record<string, unknown>>({});
const sourceStatus = reactive<Record<string, string>>({});
const sourceErrors = reactive<Record<string, string>>({});
const lastUpdated = reactive<Record<string, string>>({});
const sourceArtifacts = reactive<
    Record<string, { id: string; total_bytes: number; expires_at: string }>
>({});
const artifactPages = reactive<
    Record<string, { content: string; next_offset: number; has_more: boolean }>
>({});
const artifactErrors = reactive<Record<string, string>>({});
// Keep SSR and the first client render identical; start the live clock on mount.
const now = ref(0);
const busy = ref(false);
const actionError = ref("");
const actionNotice = ref("");
const dialogText = ref("");
const dialogRef = ref<HTMLDialogElement | null>(null);
const hostConfirmRef = ref<HTMLDialogElement | null>(null);
const pendingHostAction = ref<{
    id: string;
    label: string;
    text: string;
    document?: { content: string; language: string; title: string };
} | null>(null);
const instanceVersion = ref(0);
let persistedState = "{}";
let applyingRemote = false;
let persistTimer: ReturnType<typeof setTimeout> | null = null;
let instancePoll: ReturnType<typeof setInterval> | null = null;
let pollRebind: ReturnType<typeof setTimeout> | null = null;
function widgetErrorMessage(error: unknown): string {
    const status =
        (
            error as {
                statusCode?: number;
                status?: number;
                response?: { status?: number };
            } | null
        )?.statusCode ??
        (error as { status?: number; response?: { status?: number } } | null)
            ?.status ??
        (error as { response?: { status?: number } } | null)?.response?.status;
    if (status === 401) return "Session expired. Sign in again.";
    if (status === 403) return "Access to this widget was denied.";
    if (status === 404)
        return "Widget route or revision was not found. Refresh the connector.";
    if (status === 502 || status === 504)
        return "The widget API gateway is temporarily unavailable. Retry after the service recovers.";
    if (status === 503)
        return "The connector or widget API is temporarily unavailable.";
    // A failed HTTP request can include "[POST]" in its message. Keep the
    // server's response visible so upstream plugin failures are diagnosable.
    if (
        !status &&
        /NetworkError|Failed to fetch|<no response>/i.test(
            extractApiError(error).message,
        )
    )
        return "Cannot reach the widget API. It may be temporarily unavailable.";
    return extractApiError(error).message;
}
const refreshing = ref(false);

const lifecycle = computed(() =>
    resolveWidgetLifecycle({
        sources: props.definition.sources ?? [],
        status: sourceStatus,
        data,
        parametersReady: parametersReady.value,
        refreshing: refreshing.value,
        snapshot: !!props.snapshot || props.mode === "snapshot",
    }),
);
const configuredParameters = ref<Record<string, unknown> | null>(null);

const params = computed(
    () =>
        configuredParameters.value ?? {
            ...widgetParameterDefaults(props.definition.parameters),
            ...(props.parameters ?? {}),
        },
);

const parameterErrors = computed(() =>
    widgetParameterErrors(props.definition.parameters, params.value),
);
const canExecuteSources = computed(
    () =>
        parametersReady.value &&
        !props.snapshot &&
        props.mode !== "snapshot" &&
        !props.hostActionsOnly,
);
const parametersReady = computed(
    () => Object.keys(parameterErrors.value).length === 0,
);
const context = computed<WidgetContext>(() => ({
    sources: data,
    state,
    params: params.value,
    status: sourceStatus,
    errors: sourceErrors,
    updated: lastUpdated,
    now: now.value,
    resourceLoader: loadResource,
    resourceIdentity: JSON.stringify([
        props.authorizationId ?? "anonymous",
        props.connectorId,
        props.pluginId,
        props.definition.id,
        props.definition.revision,
        params.value,
    ]),
    videoStreamUrl: canExecuteSources.value
        ? videoStreamUrl
        : undefined,
    playbackLoader: canExecuteSources.value
        ? openPlayback
        : undefined,
    playbackContextKey: JSON.stringify([
        props.connectorId,
        props.pluginId,
        props.definition.id,
        props.definition.revision,
        params.value,
        state,
        canExecuteSources.value,
    ]),
    playbackEvent: queuePlaybackEvent,
}));

watch(() => props.authorizationId, (current, previous) => {
    if (current === previous || previous === undefined) return;
    for (const controller of controllers.values()) controller.abort();
    for (const record of [data, sourceStatus, sourceErrors, sourceArtifacts, artifactPages, artifactErrors, lastUpdated]) {
        for (const key of Object.keys(record)) delete record[key];
    }
});
watch(() => props.refreshGeneration, (current, previous) => {
    if (current === previous || previous === undefined) return;
    void refreshAll();
});

type PendingPlaybackEvent = {
    actionId: string;
    event: WidgetPlaybackEvent;
    path: string;
    revision: number;
    parameters: Record<string, unknown>;
    state: Record<string, unknown>;
};
const pendingPlaybackEvents = new Map<string, PendingPlaybackEvent>();
const maxPendingPlaybackEvents = 32;
let writingPlaybackProgress = false;
let playbackProgressTimer: ReturnType<typeof setTimeout> | undefined;

function queuePlaybackEvent(actionId: string, event: WidgetPlaybackEvent, contextKey?: string) {
    if (!canExecuteSources.value || contextKey !== context.value.playbackContextKey) return;
    const action = props.definition.actions?.find(candidate => candidate.id === actionId);
    if (!action || action.kind && action.kind !== "tool" || !action.tool || action.confirm || !action.background_progress) return;
    if (!event.item_id || !Number.isFinite(event.position_seconds) || event.position_seconds < 0 ||
        !Number.isFinite(event.duration_seconds) || event.duration_seconds < 0) return;

    const key = `${actionId}\u0000${event.item_id}`;
    if (!pendingPlaybackEvents.has(key) && pendingPlaybackEvents.size >= maxPendingPlaybackEvents) {
        const oldest = pendingPlaybackEvents.keys().next().value;
        if (oldest) pendingPlaybackEvents.delete(oldest);
    }
    pendingPlaybackEvents.set(key, {
        actionId,
        event,
        path: widgetPath.value,
        revision: props.definition.revision,
        parameters: { ...params.value },
        state: { ...state },
    });
    if (!playbackProgressTimer) {
        playbackProgressTimer = setTimeout(() => {
            playbackProgressTimer = undefined;
            void flushPlaybackEvents();
        }, 150);
    }
}

async function flushPlaybackEvents() {
    if (writingPlaybackProgress) return;
    writingPlaybackProgress = true;
    try {
        while (pendingPlaybackEvents.size > 0) {
            const [key, pending] = pendingPlaybackEvents.entries().next().value as [string, PendingPlaybackEvent];
            pendingPlaybackEvents.delete(key);
            try {
                await api.request(
                    `${pending.path}/actions/${encodeURIComponent(pending.actionId)}/invoke`,
                    {
                        method: "POST",
                        keepalive: true,
                        retry: false,
                        body: {
                            revision: pending.revision,
                            parameters: pending.parameters,
                            state: pending.state,
                            event: pending.event,
                        },
                    },
                );
            } catch {
                // Progress is optional and cannot interrupt media playback.
            }
        }
    } finally {
        writingPlaybackProgress = false;
    }
}
const releases = new Map<string, () => void>();
const inFlight = new Set<string>();
const controllers = new Map<string, AbortController>();
const generations = new Map<string, number>();
const timers = new Map<string, ReturnType<typeof setTimeout>>();
let observer: IntersectionObserver | null = null;
let clock: ReturnType<typeof setInterval> | null = null;
let active = true;

interface ToolCallResponse {
    result?: {
        structuredContent?: Record<string, unknown>;
        content?: Array<{ type?: string; text?: string }>;
        isError?: boolean;
    };
}
async function loadParameterOptions(
    parameterId: string,
    query: string,
    signal: AbortSignal,
): Promise<WidgetSelectorResponse> {
    return api.request<WidgetSelectorResponse>(
        `${widgetPath.value}/parameters/${encodeURIComponent(parameterId)}/options`,
        {
            method: "POST",
            body: {
                revision: props.definition.revision,
                query,
            },
            signal,
            retry: false,
        },
    );
}
function decodeResult(reply: ToolCallResponse): unknown {
    if (reply.result?.structuredContent) return reply.result.structuredContent;
    const text =
        reply.result?.content?.find((item) => item.type === "text")?.text ?? "";
    try {
        return JSON.parse(text);
    } catch {
        throw new Error("Tool did not return valid JSON");
    }
}
const widgetPath = computed(
    () =>
        `/v1/widgets/${encodeURIComponent(props.connectorId)}/${encodeURIComponent(props.pluginId)}/${encodeURIComponent(props.definition.id)}`,
);
const widgetRequest = computed(() => ({
    revision: props.definition.revision,
    parameters: params.value,
}));
const instancePath = computed(
    () => `/v1/widget-instances/${encodeURIComponent(props.instanceId || "")}`,
);
async function loadInstance() {
    if (!props.instanceId || props.mode === "snapshot" || props.snapshot)
        return;
    try {
        const current = await api.request<{
            state: Record<string, unknown>;
            state_version: number;
        }>(instancePath.value);
        if (!active || current.state_version <= instanceVersion.value) return;
        if (persistTimer) return;
        applyingRemote = true;
        for (const key of Object.keys(state)) delete state[key];
        Object.assign(state, current.state || {});
        persistedState = JSON.stringify(state);
        instanceVersion.value = current.state_version;
        applyingRemote = false;
        for (const source of props.definition.sources ?? [])
            void refreshSource(source, true);
    } catch {
        /* Legacy placements remain usable while registration catches up. */
    }
}
async function persistState() {
    if (persistTimer) {
        clearTimeout(persistTimer);
        persistTimer = null;
    }
    if (!props.instanceId || props.mode === "snapshot" || props.snapshot)
        return;
    if (!instanceVersion.value) await loadInstance();
    if (!instanceVersion.value) return;
    const next = JSON.stringify(state);
    if (next === persistedState) return;
    const result = await api.request<{
        state_version: number;
        state: Record<string, unknown>;
    }>(`${instancePath.value}/state`, {
        method: "POST",
        body: {
            expected_version: instanceVersion.value,
            idempotency_key: crypto.randomUUID(),
            state: { ...state },
        },
    });
    applyingRemote = true;
    for (const key of Object.keys(state)) delete state[key];
    Object.assign(state, result.state);
    applyingRemote = false;
    instanceVersion.value = result.state_version;
    persistedState = JSON.stringify(state);
}
watch(
    state,
    () => {
        if (
            applyingRemote ||
            !props.instanceId ||
            props.mode === "snapshot" ||
            props.snapshot
        )
            return;
        if (JSON.stringify(state) === persistedState) return;
        if (persistTimer) clearTimeout(persistTimer);
        persistTimer = setTimeout(() => {
            void persistState().catch((error) => {
                actionError.value = widgetErrorMessage(error);
                void loadInstance();
            });
        }, 350);
    },
    { deep: true },
);
async function loadResource(
    id: string,
    itemId?: string,
    signal?: AbortSignal,
): Promise<{ url: string; mime: string }> {
    if (!props.definition.resources?.some((resource) => resource.id === id)) {
        throw new Error("Resource is unavailable");
    }

    signal?.throwIfAborted();

    const response = await fetch(
        api.resolveUrl(
            `${widgetPath.value}/resources/${encodeURIComponent(id)}`,
        ),
        {
            method: "POST",
            credentials: "include",
            signal,
            headers: {
                "Content-Type": "application/json",
            },
            body: JSON.stringify({
                ...widgetRequest.value,
                state: { ...state },
                event: itemId,
            }),
        },
    );

    if (!response.ok) {
        const requestId = response.headers.get("X-Request-ID");
        throw new Error(`Resource unavailable (${response.status})${requestId ? `; request ${requestId}` : ""}`);
    }

    const mime = response.headers.get("Content-Type")?.split(";")[0] || "";

    const blob = await response.blob();

    signal?.throwIfAborted();

    if (!mime || blob.size > 8 * 1024 * 1024) {
        throw new Error("Resource is invalid or too large");
    }

    return {
        url: URL.createObjectURL(blob),
        mime,
    };
}
const openPlayback: WidgetPlaybackLoader = async (
    id,
    itemId,
    signal,
) => {
    if (!canExecuteSources.value) {
        throw new Error("Live playback is unavailable");
    }

    const resource = props.definition.resources?.find(
        (resource) => resource.id === id,
    );

    if (!resource?.mime_types?.length) {
        throw new Error("Video resource unavailable");
    }

    const hls = resource.mime_types.every(
        (mime) =>
            mime === "application/vnd.apple.mpegurl" ||
            mime === "application/x-mpegurl",
    );

    if (
        !hls &&
        resource.mime_types.some(
            (mime) => !mime.startsWith("video/"),
        )
    ) {
        throw new Error("Invalid video resource");
    }

    // Preserve legacy resources without weakening private
    // resolver-backed playback.
    if (!resource.resolver) {
      const url = videoStreamUrl(id, itemId);

        if (!url) {
            throw new Error("Video unavailable");
        }

        return {
            id: "",
            provider: hls ? "hls" : "file",
            url,
            expiresAt: Number.MAX_SAFE_INTEGER,
            idleTimeoutSeconds: 0,
            close: async () => {},
        };
    }

    return createWidgetPlayback(
        api.resolveUrl(
            `${widgetPath.value}/resources/${encodeURIComponent(id)}/playback`,
        ),
        {
            revision: props.definition.revision,
            parameters: { ...params.value },
            state: { ...state },
            event: resource.item_key ? itemId : undefined,
        },
        hls ? "hls" : "file",
        signal,
    );
};

function videoStreamUrl(id: string, itemId?: string): string {
    const resource = props.definition.resources?.find(
        (resource) => resource.id === id,
    );
    if (!canExecuteSources.value || resource?.resolver) {
        return "";
    }
    if (
        !resource ||
        !resource.mime_types?.length ||
        typeof window === "undefined"
    )
        return "";
    const hls = resource.mime_types.every(
        (mime) =>
            mime === "application/vnd.apple.mpegurl" ||
            mime === "application/x-mpegurl",
    );
    if (!hls && resource.mime_types.some((mime) => !mime.startsWith("video/")))
        return "";
    const url = new URL(
        api.resolveUrl(
            `${widgetPath.value}/resources/${encodeURIComponent(id)}/${hls ? "hls" : "stream"}`,
        ),
        window.location.origin,
    );
    url.searchParams.set("revision", String(props.definition.revision));
    if (itemId) url.searchParams.set("item_id", itemId);
    return url.toString();
}
async function configureWidget(values: Record<string, unknown>) {
    if (props.instanceId || props.snapshot || props.mode === "snapshot") {
        return;
    }

    const errors = widgetParameterErrors(props.definition.parameters, values);

    if (Object.keys(errors).length) return;

    stopPolling();

    for (const timer of timers.values()) {
        clearTimeout(timer);
    }

    timers.clear();

    if (pollRebind) {
        clearTimeout(pollRebind);
        pollRebind = null;
    }

    for (const [id, controller] of controllers) {
        generations.set(id, (generations.get(id) ?? 0) + 1);

        controller.abort();
    }

    controllers.clear();
    inFlight.clear();

    for (const record of [
        data,
        sourceStatus,
        sourceErrors,
        sourceArtifacts,
        artifactPages,
        artifactErrors,
        lastUpdated,
    ]) {
        for (const key of Object.keys(record)) {
            delete record[key];
        }
    }

    configuredParameters.value = { ...values };

    await nextTick();

    if (!canExecuteSources.value) return;

    for (const source of props.definition.sources ?? []) {
        if (["polling", "event", "stream"].includes(source.refresh || "")) {
            startPolling(source);
        } else {
            void refreshSource(source, false, true);
        }
    }
}
function acceptEnvelope(source: WidgetSource, envelope: WidgetEnvelope) {
    if (!active || !parametersReady.value) return;
    if (!active) return;
    const previous = JSON.stringify(data[source.id]);
    if (envelope.artifact?.id) sourceArtifacts[source.id] = envelope.artifact;
    else if (envelope.status === "ready" || envelope.status === "empty") {
        delete sourceArtifacts[source.id];
        delete artifactPages[source.id];
    }
    if (envelope.status === "denied")
        envelope = { ...envelope, status: "permission_denied", data: null };
    const authorized = envelope.status !== "permission_denied";
    const failed = envelope.status === "error" || envelope.status === "stale" || envelope.status === "partial";
    if (authorized && envelope.data !== undefined && (!failed || data[source.id] === undefined))
        data[source.id] = envelope.data;
    if (envelope.timestamp) lastUpdated[source.id] = envelope.timestamp;
    if (envelope.status === "permission_denied") delete data[source.id];
    sourceStatus[source.id] =
        failed && data[source.id] !== undefined
            ? "stale"
            : envelope.status === "ready" && isEmptyWidgetData(envelope.data)
            ? "empty"
            : envelope.status;
    if (envelope.status === "ready" || envelope.status === "empty")
        delete sourceErrors[source.id];
    else if (envelope.error) sourceErrors[source.id] = envelope.error;
    if (
        previous !== JSON.stringify(data[source.id]) &&
        (envelope.status === "ready" || envelope.status === "empty")
    ) {
        for (const dependent of props.definition.sources ?? []) {
            if (
                dependent.id !== source.id &&
                sourceReferences(dependent, source.id) &&
                !timers.has(dependent.id)
            )
                scheduleRefresh(dependent);
        }
    }
}
async function refreshSource(source: WidgetSource, replace = false, explicit = false) {
    if (!canExecuteSources.value) return;
    if (
        !active ||
        (!visible.value && !explicit) ||
        document.hidden ||
        props.snapshot ||
        props.mode === "snapshot"
    )
        return;
    if (inFlight.has(source.id) && !replace) return;
    controllers.get(source.id)?.abort();
    const controller = new AbortController();
    controllers.set(source.id, controller);
    const generation = (generations.get(source.id) ?? 0) + 1;
    generations.set(source.id, generation);
    inFlight.add(source.id);
    sourceStatus[source.id] =
        data[source.id] === undefined
            ? "loading"
            : sourceStatus[source.id] || "ready";
    try {
        const reply = await api.request<{
            data: unknown;
            timestamp: string;
            status?: string;
            artifact?: { id: string; total_bytes: number; expires_at: string };
        }>(
            `${widgetPath.value}/sources/${encodeURIComponent(source.id)}/snapshot`,
            {
                method: "POST",
                body: { ...widgetRequest.value, state: { ...state } },
                signal: controller.signal,
            },
        );
        if (
            active &&
            !controller.signal.aborted &&
            generations.get(source.id) === generation
        ) {
            acceptEnvelope(source, {
                status: reply.status || "ready",
                data: reply.data,
                timestamp: reply.timestamp,
                artifact: reply.artifact,
            });
        }
    } catch (error) {
        if (
            active &&
            generations.get(source.id) === generation &&
            !controller.signal.aborted
        ) {
            const status =
                (error as { statusCode?: number; status?: number })
                    .statusCode ?? (error as { status?: number }).status;
            sourceStatus[source.id] =
                status === 401 || status === 403
                    ? "permission_denied"
                    : data[source.id] === undefined
                      ? "error"
                      : "stale";
            sourceErrors[source.id] = widgetErrorMessage(error);
            if (sourceStatus[source.id] === "permission_denied")
                delete data[source.id];
        }
    } finally {
        if (generations.get(source.id) === generation) {
            inFlight.delete(source.id);
            controllers.delete(source.id);
        }
    }
}
async function readArtifactPage(sourceId: string) {
    const artifact = sourceArtifacts[sourceId];
    if (!artifact) return;
    const offset = artifactPages[sourceId]?.has_more
        ? artifactPages[sourceId].next_offset
        : 0;
    delete artifactErrors[sourceId];
    try {
        artifactPages[sourceId] = await api.request<{
            content: string;
            next_offset: number;
            has_more: boolean;
        }>(
            `${widgetPath.value}/sources/${encodeURIComponent(sourceId)}/artifacts/${encodeURIComponent(artifact.id)}`,
            {
                query: {
                    revision: props.definition.revision,
                    view: "page",
                    offset,
                    limit: 4096,
                },
            },
        );
    } catch (error) {
        artifactErrors[sourceId] = widgetErrorMessage(error);
    }
}
async function refreshAll() {
    if (!canExecuteSources.value) return;
    if (props.snapshot || props.mode === "snapshot") return;
    refreshing.value = true;
    actionError.value = "";
    try {
        if (props.instanceId) {
            await persistState();
            if (instanceVersion.value) {
                const result = await api.request<{
                    state_version: number;
                    sources: Record<string, WidgetEnvelope>;
                }>(`${instancePath.value}/refresh`, {
                    method: "POST",
                    body: {
                        expected_version: instanceVersion.value,
                        idempotency_key: crypto.randomUUID(),
                    },
                });
                instanceVersion.value = result.state_version;
                for (const source of props.definition.sources ?? [])
                    if (result.sources[source.id])
                        acceptEnvelope(source, result.sources[source.id]!);
                return;
            }
        }
        await Promise.all(
            (props.definition.sources ?? [])
                .filter((source) => !source.internal)
                .map((source) => refreshSource(source, true)),
        );
    } catch (error) {
        actionError.value = widgetErrorMessage(error);
    } finally {
        refreshing.value = false;
    }
}
function stopPolling() {
    for (const release of releases.values()) release();
    releases.clear();
}
function startPolling(source: WidgetSource) {
    if (!canExecuteSources.value) return;
    if (
        !active ||
        !visible.value ||
        document.hidden ||
        releases.has(source.id) ||
        props.mode === "snapshot"
    )
        return;
    const path = `${widgetPath.value}/sources/${encodeURIComponent(source.id)}/subscriptions`;
    const body = { ...widgetRequest.value, state: { ...state } };
    releases.set(
        source.id,
        acquireWidgetSubscription(
            JSON.stringify([path, body]),
            api.request,
            api.resolveUrl(path),
            body,
            source.interval_seconds || 2,
            (envelope) =>
                acceptEnvelope(source, {
                    ...envelope,
                    error: envelope.error
                        ? widgetErrorMessage({ message: envelope.error })
                        : undefined,
                }),
        ),
    );
}
function onDocumentVisibility() {
    if (!canExecuteSources.value) return;
    if (props.snapshot) return;
    if (document.hidden) {
        stopPolling();
        for (const controller of controllers.values()) controller.abort();
    } else if (visible.value)
        for (const source of props.definition.sources ?? []) {
            if (
                ["polling", "event", "stream"].includes(source.refresh || "") &&
                props.mode !== "snapshot"
            )
                startPolling(source);
            else if (sourceStatus[source.id] === undefined)
                void refreshSource(source);
        }
}
function sourceReferences(source: WidgetSource, id: string): boolean {
    const bindings = JSON.stringify([source.arguments, source.when]);
    return (
        bindings.includes(`$sources.${id}.`) ||
        bindings.includes(`"$sources.${id}"`)
    );
}
function reactiveSources(): WidgetSource[] {
    const sources = (props.definition.sources ?? []).filter(
        (source) => !source.internal,
    );
    const marked = new Set<string>();
    let changed = true;
    while (changed) {
        changed = false;
        for (const source of sources) {
            if (marked.has(source.id)) continue;
            const bindings = JSON.stringify([source.arguments, source.when]);
            if (
                /\$state\./.test(bindings) ||
                [...marked].some((id) => sourceReferences(source, id))
            ) {
                marked.add(source.id);
                changed = true;
            }
        }
    }
    return sources.filter((source) => marked.has(source.id));
}
function scheduleRefresh(source: WidgetSource) {
    if (!canExecuteSources.value) return;
    const prior = timers.get(source.id);
    if (prior) clearTimeout(prior);
    controllers.get(source.id)?.abort();
    generations.set(source.id, (generations.get(source.id) ?? 0) + 1);
    inFlight.delete(source.id);
    sourceStatus[source.id] =
        data[source.id] === undefined ? "loading" : "stale";
    timers.set(
        source.id,
        setTimeout(() => {
            timers.delete(source.id);
            void refreshSource(source, true);
        }, source.debounce_ms || 300),
    );
}
watch(
    state,
    () => {
        if (props.snapshot || props.mode === "snapshot") return;
        for (const source of reactiveSources()) scheduleRefresh(source);
        if (pollRebind) clearTimeout(pollRebind);
        pollRebind = setTimeout(() => {
            pollRebind = null;
            stopPolling();
            for (const source of props.definition.sources ?? [])
                if (
                    ["polling", "event", "stream"].includes(
                        source.refresh || "",
                    )
                )
                    startPolling(source);
        }, 350);
    },
    { deep: true },
);
function requestHostAction(actionId: string) {
    if (!parametersReady.value) return;
    const action = props.definition.actions?.find(
        (item) => item.id === actionId && item.host_button,
    );
    if (!action || busy.value) return;
    const documentSnapshot =
        action.document_input && props.canvasDocument
            ? { ...props.canvasDocument }
            : undefined;
    if (
        action.document_input &&
        (!documentSnapshot || documentSnapshot.content.length > 12000)
    ) {
        actionError.value =
            "Open a Canvas document of at most 12 KB to use this action.";
        return;
    }
    if (action.confirm) {
        pendingHostAction.value = {
            id: action.id,
            label: action.label || action.id,
            text: action.confirm_text || `Run ${action.label || action.id}?`,
            document: documentSnapshot,
        };
        void nextTick(() => hostConfirmRef.value?.showModal());
    } else void invoke(action.id, undefined, undefined, documentSnapshot);
}
function confirmHostAction() {
    const pending = pendingHostAction.value;
    pendingHostAction.value = null;
    hostConfirmRef.value?.close();
    if (pending)
        void invoke(pending.id, undefined, undefined, pending.document);
}
async function invoke(
    actionId: string,
    eventValue?: unknown,
    item?: unknown,
    documentSnapshot?: { content: string; language: string; title: string },
) {
    if (!parametersReady.value) return;
    if (props.mode === "snapshot" || props.snapshot) {
        actionError.value = "Saved snapshots are read-only.";
        return;
    }
    const action = props.definition.actions?.find(
        (item) => item.id === actionId,
    );
    if (!action || busy.value) return;
    actionError.value = "";
    actionNotice.value = "";
    busy.value = true;
    try {
        if (props.instanceId) await persistState();
        if (action.kind && action.kind !== "tool") {
            const resolved = resolveWidgetArguments(action.value, {
                ...context.value,
                item,
                event: { value: eventValue },
            });
            const value =
                typeof resolved === "string"
                    ? resolved.slice(0, 2000)
                    : String(resolved ?? "");
            switch (action.kind) {
                case "refresh": {
                    const ids = action.refresh_sources?.length
                        ? action.refresh_sources
                        : (props.definition.sources ?? [])
                              .filter((source) => !source.internal)
                              .map((source) => source.id);
                    if (
                        props.instanceId &&
                        ids.length ===
                            (props.definition.sources ?? []).filter(
                                (source) => !source.internal,
                            ).length
                    )
                        await refreshAll();
                    else
                        await Promise.all(
                            ids.map((id) => {
                                const source = props.definition.sources?.find(
                                    (source) => source.id === id,
                                );
                                return source
                                    ? refreshSource(source, true)
                                    : Promise.resolve();
                            }),
                        );
                    break;
                }
                case "state":
                    if (action.target) state[action.target] = resolved;
                    await persistState();
                    break;
                case "navigate": {
                    const target = safeWidgetRoute(action.target);
                    if (!target)
                        throw new Error("Navigation target is unavailable");
                    await navigateTo(target);
                    break;
                }
                case "dialog":
                    dialogText.value = value;
                    await nextTick();
                    dialogRef.value?.showModal();
                    break;
                case "copy":
                    await navigator.clipboard.writeText(value);
                    actionNotice.value = "Copied.";
                    break;
                case "download": {
                    if (!action.target)
                        throw new Error("Resource is unavailable");
                    const resource = await loadResource(
                        action.target,
                        value || undefined,
                    );
                    const link = document.createElement("a");
                    link.href = resource.url;
                    link.download = action.target;
                    link.click();
                    setTimeout(() => URL.revokeObjectURL(resource.url), 60_000);
                    break;
                }
                case "link": {
                    const target = safeWidgetLink(action.target);
                    if (!target) throw new Error("Link is unavailable");
                    window.open(target, "_blank", "noopener,noreferrer");
                    break;
                }
                case "auth": {
                    const result = await api.request<{ authorize_url: string }>(
                        "/v1/integrations/oauth/start",
                        {
                            method: "POST",
                            body: {
                                connector_id: props.connectorId,
                                server_id: props.pluginId,
                                provider: props.pluginId,
                            },
                        },
                    );
                    if (
                        !result.authorize_url ||
                        new URL(result.authorize_url).protocol !== "https:"
                    )
                        throw new Error("Authentication URL is unavailable");
                    window.location.assign(result.authorize_url);
                    break;
                }
                case "send_to_chat":
                    await navigateTo({ path: "/", query: { prompt: value } });
                    break;
                default:
                    throw new Error("Unsupported action");
            }
            return;
        }
        let approvalId: string | undefined;
        if (action.confirm) {
            const approval = await api.request<{ approval_id: string }>(
                `${widgetPath.value}/actions/${encodeURIComponent(actionId)}/approve`,
                {
                    method: "POST",
                    body: {
                        ...widgetRequest.value,
                        state,
                        event: eventValue,
                        document: documentSnapshot,
                    },
                },
            );
            approvalId = approval.approval_id;
        }
        let reply: ToolCallResponse;
        if (props.instanceId && instanceVersion.value) {
            const instanceReply = await api.request<{
                state_version: number;
                result: ToolCallResponse;
            }>(
                `${instancePath.value}/actions/${encodeURIComponent(actionId)}`,
                {
                    method: "POST",
                    body: {
                        expected_version: instanceVersion.value,
                        idempotency_key: crypto.randomUUID(),
                        event: eventValue,
                        document: documentSnapshot,
                        approval_id: approvalId,
                    },
                },
            );
            instanceVersion.value = instanceReply.state_version;
            reply = instanceReply.result;
        } else
            reply = await api.request<ToolCallResponse>(
                `${widgetPath.value}/actions/${encodeURIComponent(actionId)}/invoke`,
                {
                    method: "POST",
                    body: {
                        ...widgetRequest.value,
                        state,
                        event: eventValue,
                        document: documentSnapshot,
                        approval_id: approvalId,
                    },
                },
            );
        if (reply.result?.isError)
            throw new Error(
                reply.result.content?.[0]?.text || "Tool returned an error",
            );
        if (props.snapshot) {
            actionNotice.value =
                "Action completed. Saved snapshot is unchanged.";
            return;
        }
        if (action.result_source) {
            data[action.result_source] = decodeResult(reply);
            lastUpdated[action.result_source] = new Date().toISOString();
        }
        const refreshIds = action.refresh_sources?.length
            ? action.refresh_sources
            : (props.definition.sources ?? [])
                  .filter((source) => !source.internal)
                  .map((source) => source.id);
        await Promise.all(
            refreshIds.map((id) => {
                const source = props.definition.sources?.find(
                    (item) => item.id === id,
                );
                return source ? refreshSource(source) : Promise.resolve();
            }),
        );
    } catch (error) {
        actionError.value = widgetErrorMessage(error);
    } finally {
        busy.value = false;
    }
}
onMounted(() => {
    void loadInstance();
    if (props.instanceId)
        instancePoll = setInterval(() => {
            if (!document.hidden) void loadInstance();
        }, 2000);
    now.value = Date.now();
    clock = setInterval(() => {
        now.value = Date.now();
    }, 1000);
    if (props.snapshot)
        for (const [id, value] of Object.entries(props.snapshot)) {
            data[id] = value.data;
            lastUpdated[id] = value.timestamp;
            sourceStatus[id] = "snapshot";
        }
    document.addEventListener("visibilitychange", onDocumentVisibility);
    observer = new IntersectionObserver((entries) => {
        const wasVisible = visible.value;
        visible.value = Boolean(entries[0]?.isIntersecting);
        if (visible.value && !wasVisible && !props.hostActionsOnly)
            for (const source of props.definition.sources ?? []) {
                if (props.snapshot) continue;
                if (
                    ["polling", "event", "stream"].includes(
                        source.refresh || "",
                    ) &&
                    props.mode !== "snapshot"
                )
                    startPolling(source);
                else if (sourceStatus[source.id] === undefined)
                    void refreshSource(source);
            }
        else if (!visible.value && wasVisible) stopPolling();
    });
    if (root.value) observer.observe(root.value);
});
onUnmounted(() => {
    if (playbackProgressTimer) clearTimeout(playbackProgressTimer);
    playbackProgressTimer = undefined;
    void flushPlaybackEvents();
    active = false;
    if (persistTimer) clearTimeout(persistTimer);
    if (instancePoll) clearInterval(instancePoll);
    if (pollRebind) clearTimeout(pollRebind);
    for (const timer of timers.values()) clearTimeout(timer);
    for (const controller of controllers.values()) controller.abort();
    if (clock) clearInterval(clock);
    document.removeEventListener("visibilitychange", onDocumentVisibility);
    observer?.disconnect();
    stopPolling();
});
</script>

<template>
    <div ref="root" class="min-w-0 w-full">
        <WidgetsWidgetShell
            :title="definition.name"
            :description="definition.description"
            :size="size"
            :refreshable="canExecuteSources"
            :host-actions-only="hostActionsOnly"
            :refreshing="refreshing"
            @refresh="refreshAll"
        >
            <!-- Widget content -->

            <template v-if="!hostActionsOnly">
                <WidgetsWidgetParameterForm
                    v-if="
                        !parametersReady &&
                        !instanceId &&
                        !snapshot &&
                        mode !== 'snapshot'
                    "
                    :parameters="definition.parameters"
                    :values="params"
                    :busy="busy"
                    :selectors="definition.parameter_selectors"
                    :load-options="loadParameterOptions"
                    @submit="configureWidget"
                />

                <UAlert
                    v-else-if="
                        !parametersReady && !snapshot && mode !== 'snapshot'
                    "
                    color="warning"
                    variant="soft"
                    icon="i-lucide-settings-2"
                    title="Configuration required"
                    description="This widget instance is missing valid parameters."
                />

                <template v-else>
                    <UButton
                        v-if="configuredParameters && !instanceId && !snapshot && mode !== 'snapshot'"
                        size="xs"
                        color="neutral"
                        variant="ghost"
                        class="mb-2"
                        @click="configuredParameters = null"
                    >
                        Back to selection
                    </UButton>
                    <WidgetsWidgetStatus
                        :state="lifecycle.state"
                        :failed-count="lifecycle.failedSources.length"
                        :refreshing="refreshing"
                        @retry="refreshAll"
                    />

                    <WidgetsWidgetNode
                        v-if="lifecycle.renderContent"
                        :node="definition.root"
                        :context="context"
                        :busy="busy || mode === 'snapshot' || !!snapshot"
                        @action="invoke"
                        @input="
                            (id, value) => {
                                state[id] = value;
                            }
                        "
                    />
                </template>
            </template>

            <!-- Host-managed actions -->
            <div
                v-if="definition.actions?.some((action) => action.host_button)"
                class="flex flex-wrap gap-2 border-t border-default pt-3"
                aria-label="Widget actions"
            >
                <UButton
                    v-for="action in definition.actions.filter(
                        (item) => item.host_button,
                    )"
                    :key="action.id"
                    color="neutral"
                    variant="outline"
                    size="sm"
                    :disabled="
                        busy ||
                        mode === 'snapshot' ||
                        !!snapshot ||
                        (!!action.document_input && !canvasDocument)
                    "
                    @click="requestHostAction(action.id)"
                >
                    {{ action.label || action.id }}
                </UButton>
            </div>

            <!-- Action feedback -->
            <div v-if="busy || actionNotice || actionError" class="space-y-2">
                <div
                    v-if="busy"
                    role="status"
                    class="flex items-center gap-2 text-xs text-muted"
                >
                    <UIcon
                        name="i-lucide-loader-circle"
                        class="size-4 animate-spin"
                    />
                    <span>Working…</span>
                </div>

                <p v-if="actionNotice" role="status" class="text-xs text-muted">
                    {{ actionNotice }}
                </p>

                <UAlert
                    v-if="actionError"
                    color="error"
                    variant="soft"
                    icon="i-lucide-circle-alert"
                    title="Action failed"
                    :description="actionError"
                />
            </div>

            <!-- Information dialog -->
            <dialog
                ref="dialogRef"
                class="m-auto w-[calc(100%-2rem)] max-w-lg rounded-xl border border-default bg-default p-4 text-highlighted shadow-xl backdrop:bg-black/40"
            >
                <p class="whitespace-pre-wrap break-words text-sm">
                    {{ dialogText }}
                </p>

                <form method="dialog" class="mt-4 flex justify-end">
                    <UButton type="submit" color="neutral" variant="outline">
                        Close
                    </UButton>
                </form>
            </dialog>

            <!-- Host action confirmation -->
            <dialog
                ref="hostConfirmRef"
                class="m-auto w-[calc(100%-2rem)] max-w-lg rounded-xl border border-default bg-default p-4 text-highlighted shadow-xl backdrop:bg-black/40"
                @close="pendingHostAction = null"
            >
                <h3 class="font-semibold text-highlighted">
                    {{ pendingHostAction?.label }}
                </h3>

                <p class="mt-2 text-sm">
                    {{ pendingHostAction?.text }}
                </p>

                <div
                    v-if="pendingHostAction?.document"
                    class="mt-3 rounded-lg border border-default bg-elevated p-3"
                >
                    <div class="flex items-center gap-2">
                        <UIcon
                            name="i-lucide-file-text"
                            class="size-4 text-muted"
                        />

                        <span class="text-xs font-medium">
                            Document snapshot
                        </span>
                    </div>

                    <p class="mt-1 break-words text-sm">
                        {{ pendingHostAction.document.title }}
                    </p>

                    <p class="mt-1 text-xs text-muted">
                        {{
                            pendingHostAction.document.content.length.toLocaleString()
                        }}
                        characters
                    </p>
                </div>

                <div class="mt-4 flex justify-end gap-2">
                    <UButton
                        color="neutral"
                        variant="outline"
                        @click="hostConfirmRef?.close()"
                    >
                        Cancel
                    </UButton>

                    <UButton color="primary" @click="confirmHostAction">
                        Confirm
                    </UButton>
                </div>
            </dialog>

            <!-- Diagnostics: collapsed by default -->
            <template #diagnostics>
                <div v-if="Object.keys(sourceStatus).length" class="space-y-2">
                    <h3 class="text-xs font-medium text-highlighted">
                        Data sources
                    </h3>

                    <div
                        v-for="(status, id) in sourceStatus"
                        :key="id"
                        class="space-y-1 rounded-lg border border-default p-2"
                    >
                        <div class="flex items-center justify-between gap-2">
                            <span class="min-w-0 truncate text-xs font-medium">
                                {{ id }}
                            </span>

                            <UBadge
                                size="xs"
                                variant="soft"
                                :color="
                                    status === 'permission_denied' ||
                                    status === 'error'
                                        ? 'error'
                                        : status === 'ready'
                                          ? 'success'
                                          : status === 'stale'
                                            ? 'warning'
                                            : 'neutral'
                                "
                            >
                                {{ status.replaceAll("_", " ") }}
                            </UBadge>
                        </div>

                        <p
                            v-if="sourceErrors[id]"
                            class="break-words text-xs text-error"
                        >
                            {{ sourceErrors[id] }}
                        </p>
                    </div>
                </div>

                <!-- Stored source artifacts -->
                <div
                    v-if="Object.keys(sourceArtifacts).length"
                    class="space-y-2"
                >
                    <h3 class="text-xs font-medium text-highlighted">
                        Stored results
                    </h3>

                    <div
                        v-for="(artifact, id) in sourceArtifacts"
                        :key="`artifact-${id}`"
                        class="space-y-2 rounded-lg border border-default p-2"
                    >
                        <div class="flex items-start gap-2">
                            <UIcon
                                name="i-lucide-database"
                                class="mt-0.5 size-4 shrink-0 text-muted"
                            />

                            <div class="min-w-0 flex-1">
                                <p class="truncate text-xs font-medium">
                                    {{ id }}
                                </p>

                                <p class="text-xs text-muted">
                                    {{ artifact.total_bytes.toLocaleString() }}
                                    bytes
                                </p>
                            </div>
                        </div>

                        <UButton
                            size="xs"
                            color="neutral"
                            variant="outline"
                            icon="i-lucide-file-json"
                            @click="readArtifactPage(id)"
                        >
                            {{
                                artifactPages[id]?.has_more
                                    ? "Next result page"
                                    : artifactPages[id]
                                      ? "Read from start"
                                      : "Inspect stored result"
                            }}
                        </UButton>

                        <pre
                            v-if="artifactPages[id]"
                            class="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-md bg-elevated p-2 font-mono text-xs"
                            >{{ artifactPages[id].content }}</pre
                        >

                        <p
                            v-if="artifactErrors[id]"
                            role="alert"
                            class="break-words text-xs text-error"
                        >
                            {{ artifactErrors[id] }}
                        </p>
                    </div>
                </div>
            </template>

            <!-- Quiet footer -->
            <template #footer>
                <div
                    v-if="!hostActionsOnly && Object.keys(lastUpdated).length"
                    class="flex items-center gap-1.5 text-xs text-muted"
                >
                    <UIcon name="i-lucide-clock" class="size-3.5" />

                    <span>
                        Updated
                        {{
                            new Date(
                                Object.values(lastUpdated).sort().at(-1) || "",
                            ).toLocaleTimeString()
                        }}
                    </span>
                </div>
            </template>
        </WidgetsWidgetShell>
    </div>
</template>
