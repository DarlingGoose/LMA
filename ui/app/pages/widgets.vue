<script setup lang="ts">
import { extractApiError } from "~/composables/useApi";
import type { ConnectorCapabilities, MCPServerRecord } from "~/types/api";
import type { WidgetDefinition } from "~/types/widgets";
import {
    widgetParameterDefaults,
    widgetParameterErrors,
} from "~/utils/widgetParameters";
type PluginSummary = NonNullable<
    NonNullable<ConnectorCapabilities["plugins"]>["installed"]
>[number];
type Installed = {
    connectorId: string;
    connectorName: string;
    online: boolean;
    owned: boolean;
    manageable: boolean;
    plugin: PluginSummary;
    widgets: WidgetDefinition[];
};
type WidgetEntry = { parent: Installed; definition: WidgetDefinition };
type ToolCall = {
    name: string;
    description?: string;
    readOnly?: boolean;
    confirmation?: boolean;
    policy?: string;
};

const api = useApi();
const toast = useToast();
const { connectors, refresh } = useConnectors();
const view = ref<"all" | "plugins" | "widgets">("all");
const query = ref("");
const servers = ref<MCPServerRecord[]>([]);
const loading = ref(false);
const managing = ref("");
const uninstallTarget = ref<Installed | null>(null);
const uninstallOpen = ref(false);
type BackgroundJob = {
    id: string;
    connector_id: string;
    plugin_id: string;
    widget_id: string;
    source_id: string;
    status: string;
    interval_seconds: number;
};
type BackgroundNotice = {
    id: string;
    job_id: string;
    kind: string;
    created_at: string;
};
const backgroundJobs = ref<BackgroundJob[]>([]);
const backgroundNotices = ref<BackgroundNotice[]>([]);
const backgroundBusy = ref("");
function monitoringJob(item: WidgetEntry, sourceId: string) {
    return backgroundJobs.value.find(
        (job) =>
            job.connector_id === item.parent.connectorId &&
            job.plugin_id === item.parent.plugin.id &&
            job.widget_id === item.definition.id &&
            job.source_id === sourceId,
    );
}
async function refreshBackground() {
    const [jobs, notices] = await Promise.all([
        api.request<{ items: BackgroundJob[] }>("/v1/widgets/background-jobs"),
        api.request<{ items: BackgroundNotice[] }>(
            "/v1/widgets/background-notifications",
        ),
    ]);
    backgroundJobs.value = jobs.items;
    backgroundNotices.value = notices.items;
}
async function toggleMonitoring(item: WidgetEntry, sourceId: string) {
    const key = `${item.parent.connectorId}:${item.parent.plugin.id}:${item.definition.id}:${sourceId}`;
    if (backgroundBusy.value) return;
    backgroundBusy.value = key;
    try {
        const existing = monitoringJob(item, sourceId);
        if (!existing && !canStartMonitoring(item)) {
            toast.add({
                title: "Widget configuration required",
                description:
                    "This widget requires parameters before monitoring can start.",
                color: "warning",
            });
            return;
        }
        if (existing)
            await api.request(
                `/v1/widgets/background-jobs/${encodeURIComponent(existing.id)}`,
                { method: "DELETE" },
            );
        else
            await api.request("/v1/widgets/background-jobs", {
                method: "POST",
                body: {
                    connector_id: item.parent.connectorId,
                    plugin_id: item.parent.plugin.id,
                    widget_id: item.definition.id,
                    source_id: sourceId,
                    revision: item.definition.revision,
                    interval_seconds: 60,
                    parameters: widgetParameterDefaults(
                        item.definition.parameters,
                    ),
                },
            });
        await refreshBackground();
        toast.add({
            title: existing
                ? "Background monitoring stopped"
                : "Background monitoring enabled",
            color: "success",
        });
    } catch (error) {
        toast.add({
            title: "Could not change background monitoring",
            description: extractApiError(error).message,
            color: "error",
        });
    } finally {
        backgroundBusy.value = "";
    }
}
async function dismissBackgroundNotice(id: string) {
    try {
        await api.request(
            `/v1/widgets/background-notifications/${encodeURIComponent(id)}`,
            { method: "DELETE" },
        );
        backgroundNotices.value = backgroundNotices.value.filter(
            (notice) => notice.id !== id,
        );
    } catch (error) {
        toast.add({
            title: "Could not dismiss notification",
            description: extractApiError(error).message,
            color: "error",
        });
    }
}
async function cancelBackgroundJob(id: string) {
    if (backgroundBusy.value) return;
    backgroundBusy.value = id;
    try {
        await api.request(
            `/v1/widgets/background-jobs/${encodeURIComponent(id)}`,
            { method: "DELETE" },
        );
        await refreshBackground();
    } catch (error) {
        toast.add({
            title: "Could not stop background monitoring",
            description: extractApiError(error).message,
            color: "error",
        });
    } finally {
        backgroundBusy.value = "";
    }
}

const plugins = computed<Installed[]>(() =>
    connectors.value.flatMap((connector) =>
        (connector.capabilities?.plugins?.installed ?? []).map((plugin) => ({
            connectorId: connector.id,
            connectorName: connector.device_name || connector.id.slice(0, 8),
            online: connector.connected && connector.healthy,
            owned: !connector.shared,
            manageable:
                !connector.shared &&
                connector.connected &&
                connector.healthy &&
                !!connector.capabilities?.plugins?.allow_remote_install,
            plugin,
            widgets: (connector.capabilities?.plugins?.widgets ?? [])
                .filter((item) => item.plugin_id === plugin.id)
                .map((item) => item.definition),
        })),
    ),
);
const widgets = computed<WidgetEntry[]>(() =>
    plugins.value.flatMap((parent) =>
        parent.widgets.map((definition) => ({ parent, definition })),
    ),
);
function canStartMonitoring(item: WidgetEntry): boolean {
    if (!item.parent.online || !item.parent.plugin.enabled) {
        return false;
    }

    const parameters = widgetParameterDefaults(item.definition.parameters);

    return (
        Object.keys(
            widgetParameterErrors(item.definition.parameters, parameters),
        ).length === 0
    );
}
function toolCalls(item: Installed): ToolCall[] {
    const server = servers.value.find(
        (server) =>
            server.connector_id === item.connectorId &&
            server.server_id === item.plugin.id,
    );
    if (server?.tools?.length)
        return server.tools.map((tool) => ({
            name: tool.name,
            description: tool.description,
            readOnly: tool.read_only_hint,
            confirmation: tool.require_confirmation,
            policy: tool.policy?.mode,
        }));
    return (item.plugin.tools ?? []).map((tool) => ({
        name: tool.name,
        description: tool.description,
        readOnly: tool.read_only,
        confirmation: tool.require_confirmation,
    }));
}

const visiblePlugins = computed(() =>
    view.value === "widgets"
        ? []
        : plugins.value.filter((item) => {
              const needle = query.value.trim().toLowerCase();
              return (
                  !needle ||
                  [
                      item.plugin.id,
                      item.plugin.name,
                      item.plugin.description,
                      item.connectorName,
                      ...toolCalls(item).flatMap((tool) => [
                          tool.name,
                          tool.description,
                      ]),
                  ].some((value) => value?.toLowerCase().includes(needle))
              );
          }),
);
const visibleWidgets = computed(() =>
    view.value === "plugins"
        ? []
        : widgets.value.filter((item) => {
              const needle = query.value.trim().toLowerCase();
              return (
                  !needle ||
                  [
                      item.definition.id,
                      item.definition.name,
                      item.definition.description,
                      item.parent.plugin.id,
                      item.parent.connectorName,
                      ...(item.definition.sources ?? []).map(
                          (source) => source.tool,
                      ),
                      ...(item.definition.actions ?? []).map(
                          (action) => action.tool,
                      ),
                  ].some((value) => value?.toLowerCase().includes(needle))
              );
          }),
);

async function refreshInventory() {
    loading.value = true;
    try {
        const [, catalog] = await Promise.all([
            refresh(),
            api
                .request<
                    | { items?: MCPServerRecord[]; servers?: MCPServerRecord[] }
                    | MCPServerRecord[]
                >("/v1/mcp/servers")
                .catch(() => null),
            refreshBackground().catch(() => {}),
        ]);
        servers.value = Array.isArray(catalog)
            ? catalog
            : (catalog?.items ?? catalog?.servers ?? []);
    } finally {
        loading.value = false;
    }
}

async function managePlugin(
    item: Installed,
    action: "enable" | "disable" | "uninstall",
) {
    if (!item.manageable || managing.value) return;
    managing.value = `${item.connectorId}:${item.plugin.id}`;
    try {
        await api.request(
            `/v1/connectors/${encodeURIComponent(item.connectorId)}/plugins/manage`,
            { method: "POST", body: { action, plugin_id: item.plugin.id } },
        );
        toast.add({
            title: `${item.plugin.name || item.plugin.id} ${action === "uninstall" ? "uninstalled" : action === "enable" ? "enabled" : "disabled"}`,
            color: "success",
        });
        uninstallOpen.value = false;
        uninstallTarget.value = null;
        await refreshInventory();
    } catch (error) {
        toast.add({
            title: `Could not ${action} plugin`,
            description: String(error),
            color: "error",
        });
    } finally {
        managing.value = "";
    }
}

function confirmUninstall(item: Installed) {
    uninstallTarget.value = item;
    uninstallOpen.value = true;
}

onMounted(() => {
    void refreshInventory();
});
</script>

<template>
    <div class="mx-auto max-w-6xl space-y-6 px-3 py-5 sm:px-6 sm:py-8">
        <div class="flex flex-wrap items-start justify-between gap-3">
            <div>
                <h1 class="text-2xl font-semibold text-highlighted">
                    Installed plugins &amp; widgets
                </h1>
                <p class="mt-1 text-sm text-muted">
                    Review installed plugins, their tool calls, and the widgets
                    they provide on each device.
                </p>
            </div>
            <UButton
                size="sm"
                variant="outline"
                icon="i-lucide-refresh-cw"
                :loading="loading"
                @click="refreshInventory"
                >Refresh devices</UButton
            >
        </div>

        <div class="flex flex-wrap items-center gap-3">
            <div
                class="flex items-center gap-1 rounded-lg border border-muted bg-elevated p-1"
                aria-label="Inventory view"
            >
                <UButton
                    v-for="option in ['all', 'plugins', 'widgets'] as const"
                    :key="option"
                    size="xs"
                    :color="view === option ? 'primary' : 'neutral'"
                    :variant="view === option ? 'soft' : 'ghost'"
                    :aria-pressed="view === option"
                    @click="view = option"
                    >{{
                        option === "all"
                            ? "All"
                            : option === "plugins"
                              ? "Plugins"
                              : "Widgets"
                    }}</UButton
                >
            </div>
            <UInput
                v-model="query"
                type="search"
                icon="i-lucide-search"
                placeholder="Search names, tools, or devices…"
                aria-label="Search installed plugins and widgets"
                class="min-w-0 flex-1 sm:max-w-sm"
            />
            <UButton
                to="/plugins"
                size="sm"
                variant="ghost"
                icon="i-lucide-blocks"
                >Browse Plugin Store</UButton
            >
        </div>

        <p
            v-if="!loading && plugins.length === 0"
            class="lma-panel p-6 text-sm text-muted"
        >
            No installed plugins were reported by your devices. Connect a device
            or install a plugin to see it here.
        </p>
        <p
            v-else-if="
                !loading &&
                visiblePlugins.length === 0 &&
                visibleWidgets.length === 0
            "
            class="lma-panel p-6 text-sm text-muted"
        >
            No items match this view or search.
        </p>

        <section
            v-if="visiblePlugins.length"
            class="space-y-3"
            aria-label="Installed plugins"
        >
            <h2 class="text-base font-semibold text-highlighted">
                Plugins
                <span class="text-sm font-normal text-muted"
                    >({{ visiblePlugins.length }})</span
                >
            </h2>
            <div class="grid gap-4 lg:grid-cols-2">
                <UCard
                    v-for="item in visiblePlugins"
                    :key="`${item.connectorId}:${item.plugin.id}`"
                    class="min-w-0"
                >
                    <div class="space-y-4">
                        <div
                            class="flex flex-wrap items-start justify-between gap-2"
                        >
                            <div class="min-w-0">
                                <h3
                                    class="break-words font-semibold text-highlighted"
                                >
                                    {{ item.plugin.name || item.plugin.id }}
                                </h3>
                                <p class="break-all text-xs text-muted">
                                    {{ item.plugin.id }} ·
                                    {{ item.connectorName }}
                                </p>
                            </div>
                            <div class="flex flex-wrap gap-1">
                                <UBadge
                                    color="neutral"
                                    variant="subtle"
                                    size="xs"
                                    >{{
                                        item.plugin.kind.toUpperCase()
                                    }}</UBadge
                                >
                                <UBadge
                                    :color="
                                        item.plugin.enabled && item.online
                                            ? 'success'
                                            : 'warning'
                                    "
                                    variant="soft"
                                    size="xs"
                                    >{{
                                        !item.online
                                            ? "Offline"
                                            : item.plugin.enabled
                                              ? "Enabled"
                                              : "Disabled"
                                    }}</UBadge
                                >
                                <UBadge
                                    v-if="!item.owned"
                                    color="neutral"
                                    variant="outline"
                                    size="xs"
                                    >Shared</UBadge
                                >
                            </div>
                        </div>
                        <p
                            v-if="item.plugin.description"
                            class="text-sm text-default"
                        >
                            {{ item.plugin.description }}
                        </p>
                        <p class="text-xs text-muted">
                            {{
                                item.widgets.length ||
                                item.plugin.widget_count ||
                                0
                            }}
                            widgets · {{ toolCalls(item).length }}
                            {{
                                item.plugin.kind === "mcp"
                                    ? "discovered"
                                    : "declared"
                            }}
                            tool calls
                        </p>
                        <p
                            v-if="
                                !item.plugin.enabled &&
                                (item.plugin.widget_count || 0) > 0 &&
                                item.widgets.length === 0
                            "
                            class="text-xs text-muted"
                        >
                            Widget definitions are not advertised while this
                            plugin is disabled.
                        </p>

                        <details class="rounded-lg border border-muted p-3">
                            <summary class="cursor-pointer text-sm font-medium">
                                Tool calls ({{ toolCalls(item).length }})
                            </summary>
                            <ul
                                v-if="toolCalls(item).length"
                                class="mt-3 space-y-3"
                            >
                                <li
                                    v-for="tool in toolCalls(item)"
                                    :key="tool.name"
                                    class="min-w-0 border-t border-muted pt-2 first:border-0 first:pt-0"
                                >
                                    <div
                                        class="flex flex-wrap items-center gap-1.5"
                                    >
                                        <code
                                            class="break-all text-xs text-highlighted"
                                            >{{ tool.name }}</code
                                        >
                                        <UBadge
                                            v-if="tool.readOnly"
                                            size="xs"
                                            color="info"
                                            variant="subtle"
                                            >Read only</UBadge
                                        >
                                        <UBadge
                                            v-if="tool.confirmation"
                                            size="xs"
                                            color="warning"
                                            variant="subtle"
                                            >Confirmation</UBadge
                                        >
                                        <UBadge
                                            v-if="tool.policy"
                                            size="xs"
                                            color="neutral"
                                            variant="outline"
                                            >Policy: {{ tool.policy }}</UBadge
                                        >
                                    </div>
                                    <p
                                        v-if="tool.description"
                                        class="mt-1 text-xs text-muted"
                                    >
                                        {{ tool.description }}
                                    </p>
                                </li>
                            </ul>
                            <p v-else class="mt-2 text-xs text-muted">
                                {{
                                    item.plugin.kind === "mcp"
                                        ? "No tool catalog is currently reported for this MCP plugin."
                                        : "This plugin declares no direct tool calls."
                                }}
                            </p>
                            <p class="mt-3 text-xs text-muted">
                                These are available or declared calls. Execution
                                still follows tool policy and approvals.
                                <NuxtLink
                                    to="/mcp"
                                    class="text-primary underline"
                                    >Review tool access</NuxtLink
                                >.
                            </p>
                        </details>

                        <div
                            class="flex flex-wrap items-center gap-2 border-t border-muted pt-3"
                        >
                            <template v-if="item.manageable">
                                <UButton
                                    size="xs"
                                    :color="
                                        item.plugin.enabled
                                            ? 'warning'
                                            : 'primary'
                                    "
                                    variant="soft"
                                    :icon="
                                        item.plugin.enabled
                                            ? 'i-lucide-pause'
                                            : 'i-lucide-play'
                                    "
                                    :loading="
                                        managing ===
                                        `${item.connectorId}:${item.plugin.id}`
                                    "
                                    @click="
                                        managePlugin(
                                            item,
                                            item.plugin.enabled
                                                ? 'disable'
                                                : 'enable',
                                        )
                                    "
                                    >{{
                                        item.plugin.enabled
                                            ? "Disable"
                                            : "Enable"
                                    }}</UButton
                                >
                                <UButton
                                    size="xs"
                                    color="error"
                                    variant="outline"
                                    icon="i-lucide-trash-2"
                                    :disabled="!!managing"
                                    @click="confirmUninstall(item)"
                                    >Uninstall</UButton
                                >
                            </template>
                            <p v-else class="text-xs text-muted">
                                {{
                                    !item.owned
                                        ? "Only the device owner can manage this plugin."
                                        : !item.online
                                          ? "Connect this device to manage its plugins."
                                          : `Remote management is disabled. On the device, run: lma plugin remove ${item.plugin.id}`
                                }}
                            </p>
                        </div>
                    </div>
                </UCard>
            </div>
        </section>

        <section
            v-if="visibleWidgets.length"
            class="space-y-3"
            aria-label="Installed widgets"
        >
            <h2 class="text-base font-semibold text-highlighted">
                Widgets
                <span class="text-sm font-normal text-muted"
                    >({{ visibleWidgets.length }})</span
                >
            </h2>
            <div class="grid gap-4 lg:grid-cols-2">
                <UCard
                    v-for="item in visibleWidgets"
                    :key="`${item.parent.connectorId}:${item.parent.plugin.id}:${item.definition.id}:${item.definition.revision}`"
                    class="min-w-0"
                >
                    <div class="space-y-3">
                        <div
                            class="flex flex-wrap items-start justify-between gap-2"
                        >
                            <div class="min-w-0">
                                <h3 class="font-semibold text-highlighted">
                                    {{ item.definition.name }}
                                </h3>
                                <p class="text-xs text-muted">
                                    {{
                                        item.parent.plugin.name ||
                                        item.parent.plugin.id
                                    }}
                                    · {{ item.parent.connectorName }}
                                </p>
                            </div>
                            <UBadge
                                :color="
                                    item.parent.online &&
                                    item.parent.plugin.enabled
                                        ? 'success'
                                        : 'warning'
                                "
                                variant="soft"
                                size="xs"
                                >{{
                                    !item.parent.online
                                        ? "Offline"
                                        : item.parent.plugin.enabled
                                          ? "Live"
                                          : "Disabled"
                                }}</UBadge
                            >
                        </div>
                        <p
                            v-if="item.definition.description"
                            class="text-sm text-default"
                        >
                            {{ item.definition.description }}
                        </p>
                        <p
                            v-if="item.definition.view"
                            class="text-xs text-muted"
                        >
                            Optional custom package:
                            {{ item.definition.view.package_id }}
                            {{ item.definition.view.version }} ·
                            {{
                                item.definition.view.capabilities?.join(", ") ||
                                "parameters only"
                            }}. Enable it from a dashboard widget header.
                        </p>
                        <details class="rounded-lg border border-muted p-3">
                            <summary class="cursor-pointer text-sm font-medium">
                                Widget tool calls
                            </summary>
                            <ul class="mt-2 space-y-1 text-xs text-muted">
                                <li
                                    v-for="source in item.definition.sources ??
                                    []"
                                    :key="`source:${source.id}`"
                                >
                                    Read:
                                    <code class="break-all text-default">{{
                                        source.tool
                                    }}</code>
                                </li>
                                <li
                                    v-for="action in item.definition.actions ??
                                    []"
                                    :key="`action:${action.id}`"
                                >
                                    Action:
                                    <code class="break-all text-default">{{
                                        action.tool
                                    }}</code
                                    >{{
                                        action.confirm ? " · confirmation" : ""
                                    }}
                                </li>
                            </ul>
                            <p
                                v-if="
                                    !item.definition.sources?.length &&
                                    !item.definition.actions?.length
                                "
                                class="mt-2 text-xs text-muted"
                            >
                                No tool calls declared by this widget.
                            </p>
                        </details>
                        <WidgetsWidgetHost
                            v-if="
                                item.parent.online && item.parent.plugin.enabled
                            "
                            :connector-id="item.parent.connectorId"
                            :plugin-id="item.parent.plugin.id"
                            :definition="item.definition"
                        />
                        <p
                            v-else
                            class="rounded-lg border border-muted p-3 text-sm text-muted"
                        >
                            This widget is unavailable while its parent plugin
                            is offline or disabled.
                        </p>
                        <details
                            v-if="
                                item.parent.owned &&
                                item.definition.sources?.length
                            "
                            class="rounded-lg border border-muted p-3"
                        >
                            <summary class="cursor-pointer text-sm font-medium">
                                Background monitoring
                            </summary>
                            <p class="mt-2 text-xs text-muted">
                                Explicitly check a read-only source every
                                minute. Changes and access failures appear
                                below. Monitoring continues while this page is
                                closed.
                            </p>
                            <div
                                v-for="source in item.definition.sources"
                                :key="source.id"
                                class="mt-2 flex items-center justify-between gap-2 text-xs"
                            >
                                <span class="break-all"
                                    >{{ source.id }}
                                    <span
                                        v-if="monitoringJob(item, source.id)"
                                        class="text-muted"
                                        >·
                                        {{
                                            monitoringJob(item, source.id)
                                                ?.status
                                        }}</span
                                    ></span
                                >
                                <UButton
                                    size="xs"
                                    :color="
                                        monitoringJob(item, source.id)
                                            ? 'warning'
                                            : 'primary'
                                    "
                                    variant="soft"
                                    :disabled="
                                        !monitoringJob(item, source.id) &&
                                        !canStartMonitoring(item)
                                    "
                                    :loading="
                                        backgroundBusy ===
                                        `${item.parent.connectorId}:${item.parent.plugin.id}:${item.definition.id}:${source.id}`
                                    "
                                    @click="toggleMonitoring(item, source.id)"
                                    >{{
                                        monitoringJob(item, source.id)
                                            ? "Stop"
                                            : "Enable"
                                    }}</UButton
                                >
                                <p
                                    v-if="!canStartMonitoring(item)"
                                    class="mt-2 text-xs text-muted"
                                >
                                    Monitoring requires an available widget with
                                    valid parameters.
                                </p>
                            </div>
                        </details>
                        <div
                            class="border-t border-muted pt-3 text-xs text-muted"
                        >
                            Widgets belong to their parent plugin. Uninstalling
                            it removes its tools and all its widgets from this
                            device.
                            <UButton
                                v-if="item.parent.manageable"
                                class="mt-2"
                                size="xs"
                                color="error"
                                variant="outline"
                                icon="i-lucide-trash-2"
                                @click="confirmUninstall(item.parent)"
                                >Uninstall parent plugin</UButton
                            >
                        </div>
                    </div>
                </UCard>
            </div>
        </section>

        <section
            v-if="backgroundJobs.length"
            class="space-y-2"
            aria-label="Active background widget checks"
        >
            <h2 class="text-base font-semibold text-highlighted">
                Background widget checks
            </h2>
            <p class="text-xs text-muted">
                These checks continue when widgets are hidden. Stop them here,
                including when a plugin or device is offline.
            </p>
            <div
                v-for="job in backgroundJobs"
                :key="job.id"
                class="flex items-center justify-between gap-3 rounded-lg border border-muted p-3 text-sm"
            >
                <span class="min-w-0 break-all"
                    >{{ job.plugin_id }}/{{ job.widget_id }}/{{ job.source_id }}
                    <span class="text-xs text-muted"
                        >· {{ job.status }} · every
                        {{ job.interval_seconds }} seconds</span
                    ></span
                >
                <UButton
                    size="xs"
                    color="warning"
                    variant="soft"
                    :loading="backgroundBusy === job.id"
                    @click="cancelBackgroundJob(job.id)"
                    >Stop</UButton
                >
            </div>
        </section>

        <section
            v-if="backgroundNotices.length"
            class="space-y-2"
            aria-label="Background widget notifications"
        >
            <h2 class="text-base font-semibold text-highlighted">
                Background widget notifications
            </h2>
            <div
                v-for="notice in backgroundNotices"
                :key="notice.id"
                class="flex items-center justify-between gap-3 rounded-lg border border-muted p-3 text-sm"
            >
                <span
                    >{{
                        notice.kind === "changed"
                            ? "A monitored widget source changed."
                            : notice.kind === "recovered"
                              ? "A monitored widget source recovered."
                              : notice.kind === "revoked"
                                ? "Background monitoring stopped because access was revoked."
                                : "A monitored widget source is unavailable."
                    }}
                    <span class="text-xs text-muted">{{
                        new Date(notice.created_at).toLocaleString()
                    }}</span></span
                >
                <UButton
                    size="xs"
                    variant="ghost"
                    @click="dismissBackgroundNotice(notice.id)"
                    >Dismiss</UButton
                >
            </div>
        </section>

        <UModal
            v-model:open="uninstallOpen"
            title="Uninstall plugin from device?"
            :description="
                uninstallTarget
                    ? `${uninstallTarget.plugin.name || uninstallTarget.plugin.id} on ${uninstallTarget.connectorName}`
                    : undefined
            "
        >
            <template #body>
                <div class="space-y-4 text-sm">
                    <p>
                        This removes the plugin manifest from this device and
                        stops its tool calls and widgets. It does not delete the
                        Plugin Store listing.
                    </p>
                    <p
                        v-if="uninstallTarget?.widgets.length"
                        class="text-muted"
                    >
                        {{ uninstallTarget.widgets.length }} widget{{
                            uninstallTarget.widgets.length === 1 ? "" : "s"
                        }}
                        from this plugin will also be removed.
                    </p>
                    <div class="flex justify-end gap-2">
                        <UButton
                            color="neutral"
                            variant="ghost"
                            @click="uninstallOpen = false"
                            >Cancel</UButton
                        >
                        <UButton
                            v-if="uninstallTarget"
                            color="error"
                            icon="i-lucide-trash-2"
                            :loading="!!managing"
                            @click="managePlugin(uninstallTarget, 'uninstall')"
                            >Uninstall plugin</UButton
                        >
                    </div>
                </div>
            </template>
        </UModal>
    </div>
</template>
