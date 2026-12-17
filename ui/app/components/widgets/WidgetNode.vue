<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from "vue";
import type { WidgetContext, WidgetNode as Node } from "~/types/widgets";
import {
    chartBars,
    clockTime,
    formatWidgetValue,
    playbackPosition,
    resolveWidgetPath,
    safeWidgetImageUrl,
    widgetRows,
    widgetText,
} from "~/types/widgets";
import WidgetCollection from "./WidgetCollection.vue";
import WidgetVideo from "./WidgetVideo.vue";
import WidgetPdf from "./WidgetPdf.vue";
import WidgetGallery from "./WidgetGallery.vue";
import { renderSafeMarkdown } from "~/utils/markdown";
import WidgetImage from "./WidgetImage.vue";
defineOptions({ name: "WidgetNode" });
const props = defineProps<{
    node: Node;
    context: WidgetContext;
    busy?: boolean;
    depth?: number;
}>();
const emit = defineEmits<{
    action: [id: string, value?: unknown, item?: unknown];
    input: [id: string, value: string];
}>();
const depth = computed(() => props.depth ?? 0);
const activeTab = ref(0);
const visible = computed(
    () =>
        !props.node.visible ||
        Boolean(resolveWidgetPath(props.node.visible, props.context)),
);
const value = computed(() =>
    resolveWidgetPath(props.node.value, props.context),
);
const display = computed(() =>
    props.node.value
        ? formatWidgetValue(value.value, props.node.format, props.node.unit)
        : props.node.text || "Unavailable",
);
const linkUrl = computed(() => {
    if (props.node.type !== "link" || typeof value.value !== "string") return "";
    try {
        const url = new URL(value.value);
        return url.protocol === "https:" ? url.href : "";
    } catch {
        return "";
    }
});
const items = computed(() =>
    widgetRows(
        resolveWidgetPath(props.node.items, props.context),
        props.node.type === "logs" ? 200 : 100,
    ),
);
const options = computed(() =>
    widgetRows(resolveWidgetPath(props.node.options, props.context)),
);
const bars = computed(() =>
    chartBars(items.value.length ? items.value : widgetRows(value.value)),
);
const mounted = ref(false);
onMounted(() => {
    mounted.value = true;
});

const resourceUrl = ref("");
const resourceError = ref("");
let resourceGeneration = 0;
function releaseResource() {
    if (resourceUrl.value) URL.revokeObjectURL(resourceUrl.value);
    resourceUrl.value = "";
}
async function loadNodeResource() {
    const generation = ++resourceGeneration;
    if (
        !mounted.value ||
        props.node.type !== "file" ||
        !props.node.resource_id ||
        !props.context.resourceLoader
    ) {
        releaseResource();
        return;
    }
    resourceError.value = "";
    releaseResource();
    try {
        const itemId =
            typeof value.value === "string" || typeof value.value === "number"
                ? String(value.value)
                : undefined;
        const resource = await props.context.resourceLoader(
            props.node.resource_id,
            itemId,
        );
        if (generation !== resourceGeneration) {
            URL.revokeObjectURL(resource.url);
            return;
        }

        resourceUrl.value = resource.url;
    } catch {
        if (generation === resourceGeneration)
            resourceError.value = "Resource unavailable";
    }
}
watch(
    [
        () => props.node.resource_id,
        value,
        () => props.context.resourceLoader,
    ],
    () => {
        void loadNodeResource();
    },
);
onMounted(() => {
    void loadNodeResource();
});
onUnmounted(() => {
    resourceGeneration++;
    releaseResource();
});
const markdown = computed(() =>
    renderSafeMarkdown(display.value.slice(0, 2000)),
);
const numeric = computed(() => Number(value.value));
const min = computed(() =>
    Number.isFinite(props.node.min) ? Number(props.node.min) : 0,
);
const max = computed(() =>
    Number.isFinite(props.node.max) ? Number(props.node.max) : 100,
);
const progress = computed(() =>
    Number.isFinite(numeric.value) && max.value > min.value
        ? Math.min(
              100,
              Math.max(
                  0,
                  ((numeric.value - min.value) / (max.value - min.value)) * 100,
              ),
          )
        : 0,
);
const timer = computed(() => {
    const source = /^\$sources\.([A-Za-z_][A-Za-z0-9_]*)\./.exec(
        props.node.value ?? "",
    )?.[1];
    return playbackPosition(
        value.value,
        Number(resolveWidgetPath(props.node.max_value, props.context)) *
            (props.node.max_scale ?? 1),
        resolveWidgetPath(props.node.running, props.context),
        source ? props.context.updated?.[source] : undefined,
        props.context.now ?? Date.now(),
    );
});
function field(item: unknown, name: string | undefined): string {
    if (name && item && typeof item === "object" && !Array.isArray(item))
        return widgetText((item as Record<string, unknown>)[name]);
    return widgetText(item);
}
function emitAction(id: string | undefined, payload?: unknown) {
    if (id && !props.busy) emit("action", id, payload, props.context.item);
}
function changeSelect(event: Event) {
    emitAction(props.node.action_id, (event.target as HTMLSelectElement).value);
    (event.target as HTMLSelectElement).value =
        value.value == null ? "" : String(value.value);
}
function changeChoice(event: Event) {
    if (props.node.id)
        emit("input", props.node.id, (event.target as HTMLSelectElement).value);
}
function changeToggle(event: Event) {
    emitAction(
        props.node.action_id,
        (event.target as HTMLInputElement).checked,
    );
    (event.target as HTMLInputElement).checked = Boolean(value.value);
}
function changeSlider(event: Event) {
    emitAction(
        props.node.action_id,
        Number((event.target as HTMLInputElement).value),
    );
    (event.target as HTMLInputElement).value = Number.isFinite(numeric.value)
        ? String(numeric.value)
        : String(min.value);
}
function moveTab(event: KeyboardEvent) {
    const count = props.node.children?.length ?? 0;
    if (!count) return;
    if (event.key === "ArrowRight")
        activeTab.value = (activeTab.value + 1) % count;
    else if (event.key === "ArrowLeft")
        activeTab.value = (activeTab.value + count - 1) % count;
    else if (event.key === "Home") activeTab.value = 0;
    else if (event.key === "End") activeTab.value = count - 1;
    else return;
    event.preventDefault();
    const tablist = event.currentTarget as HTMLElement;
    nextTick(() =>
        tablist.querySelector<HTMLElement>('[aria-selected="true"]')?.focus(),
    );
}
</script>

<template>
    <div
        v-if="visible && depth <= 8"
        class="min-w-0"
        :class="[
            node.type === 'text' && node.variant === 'title' ? 'widget-media-title' : '',
            node.type === 'row' ? 'flex flex-wrap items-center gap-3' : '',
            node.type === 'column' ||
            node.type === 'card' ||
            node.type === 'tabs'
                ? 'flex flex-col gap-3'
                : '',
            node.type === 'grid' ? 'grid gap-3 sm:grid-cols-2' : '',
            node.type === 'card' ? 'rounded-lg border border-default p-4' : '',
        ]"
    >
        <p
            v-if="node.type === 'component' || node.type === 'slot'"
            role="status"
            class="text-sm text-muted"
        >
            Component unavailable. Install or review this widget's component
            dependencies.
        </p>
        <template v-else-if="node.type === 'tabs'">
            <h3 v-if="node.label" class="font-medium text-highlighted">
                {{ node.label }}
            </h3>
            <div
                role="tablist"
                class="flex flex-wrap gap-1 border-b border-default"
                @keydown="moveTab"
            >
                <button
                    v-for="(child, index) in (node.children ?? []).slice(
                        0,
                        128,
                    )"
                    :key="child.id || index"
                    type="button"
                    role="tab"
                    :aria-selected="activeTab === index"
                    :tabindex="activeTab === index ? 0 : -1"
                    class="rounded-t px-3 py-1.5 text-sm focus-visible:outline-2 focus-visible:outline-primary"
                    :class="
                        activeTab === index
                            ? 'bg-elevated text-highlighted'
                            : 'text-muted'
                    "
                    @click="activeTab = index"
                >
                    {{ child.label || `Tab ${index + 1}` }}
                </button>
            </div>
            <div role="tabpanel">
                <WidgetNode
                    v-if="node.children?.[activeTab]"
                    :node="node.children[activeTab]!"
                    :context="context"
                    :busy="busy"
                    :depth="depth + 1"
                    @action="
                        (id, payload, item) => emit('action', id, payload, item)
                    "
                    @input="(id, payload) => emit('input', id, payload)"
                />
            </div>
        </template>
        <template
            v-else-if="['row', 'column', 'grid', 'card'].includes(node.type)"
        >
            <h3 v-if="node.label" class="font-medium text-highlighted">
                {{ node.label }}
            </h3>
            <WidgetNode
                v-for="(child, index) in (node.children ?? []).slice(0, 128)"
                :key="child.id || index"
                :node="child"
                :context="context"
                :busy="busy"
                :depth="depth + 1"
                @action="
                    (id, payload, item) => emit('action', id, payload, item)
                "
                @input="(id, payload) => emit('input', id, payload)"
            />
        </template>
        <template v-else-if="node.type === 'icon'">
            <span class="inline-flex items-center gap-1.5 text-sm text-muted" :aria-label="node.label || undefined">
                <UIcon :name="node.icon || 'i-lucide-circle-help'" class="size-4 shrink-0" aria-hidden="true" />
                <span v-if="node.label">{{ node.label }}</span>
            </span>
        </template>
        <template v-else-if="node.type === 'link'">
            <a v-if="linkUrl" :href="linkUrl" target="_blank" rel="noopener noreferrer"
                class="inline-flex w-fit items-center gap-1.5 rounded-md px-2 py-1 text-sm font-medium text-primary hover:bg-elevated focus-visible:outline-2 focus-visible:outline-primary">
                <UIcon v-if="node.icon" :name="node.icon" class="size-4 shrink-0" aria-hidden="true" />
                {{ node.label || 'Open link' }}
                <UIcon name="i-lucide-external-link" class="size-3.5 shrink-0" aria-hidden="true" />
            </a>
            <span v-else class="text-xs text-muted">{{ node.label || 'Link' }} unavailable</span>
        </template>
        <template
            v-else-if="
                node.type === 'text' ||
                node.type === 'badge' ||
                node.type === 'statistic'
            "
        >
            <span v-if="node.label" class="inline-flex items-center gap-1 text-xs text-muted">
                <UIcon v-if="node.icon" :name="node.icon" class="size-3.5 shrink-0" aria-hidden="true" />{{ node.label }}
            </span>
            <span
                :class="[
                    node.type === 'statistic'
                        ? 'text-2xl font-semibold tabular-nums'
                        : node.type === 'badge'
                          ? 'inline-block rounded-md bg-elevated px-2 py-0.5 text-xs'
                          : node.variant === 'title'
                            ? 'text-lg font-semibold leading-tight'
                            : 'text-sm whitespace-pre-wrap break-words',
                    node.variant === 'muted'
                        ? 'text-muted'
                        : 'text-highlighted',
                ]"
                ><UIcon v-if="node.icon && !node.label" :name="node.icon" class="mr-1 inline-block size-4 align-[-0.1em]" aria-hidden="true" />{{ display }}</span
            >
        </template>
        <template v-else-if="node.type === 'markdown'">
            <span v-if="node.label" class="block text-xs text-muted">{{
                node.label
            }}</span>
            <div
                class="prose prose-sm max-w-none break-words"
                v-html="markdown"
            />
        </template>
        <template v-else-if="node.type === 'progress' || node.type === 'gauge'">
            <span class="block text-xs text-muted"
                >{{ node.label || "Progress" }}: {{ display }}</span
            >
            <div
                role="progressbar"
                :aria-label="node.label || 'Progress'"
                :aria-valuenow="Number.isFinite(numeric) ? numeric : undefined"
                :aria-valuemin="min"
                :aria-valuemax="max"
                class="h-2 overflow-hidden rounded-full bg-elevated"
            >
                <div
                    class="h-full bg-primary"
                    :style="{ width: `${progress}%` }"
                />
            </div>
        </template>
        <template v-else-if="node.type === 'timer'">
            <div class="space-y-1.5">
                <div
                    class="flex justify-between gap-2 text-xs tabular-nums text-muted"
                >
                    <span>{{ node.label || "Playback" }}</span
                    ><span>{{
                        timer
                            ? `${clockTime(timer.current)} / ${clockTime(timer.duration)}`
                            : "Unavailable"
                    }}</span>
                </div>
                <div
                    role="progressbar"
                    :aria-label="node.label || 'Playback'"
                    :aria-valuenow="
                        timer ? Math.round(timer.current) : undefined
                    "
                    :aria-valuemin="0"
                    :aria-valuemax="
                        timer ? Math.round(timer.duration) : undefined
                    "
                    class="h-1.5 overflow-hidden rounded-full bg-elevated"
                >
                    <div
                        class="h-full rounded-full bg-primary transition-[width] duration-1000"
                        :style="{ width: `${timer?.percent ?? 0}%` }"
                    />
                </div>
            </div>
        </template>
        <WidgetImage
            v-else-if="node.type === 'image'"
            :value="value"
            :resource-id="node.resource_id"
            :alt="node.label || 'Widget image'"
            :context="context"
            :size="node.image_size"
            :aspect-ratio="node.aspect_ratio"
            :object-fit="node.object_fit"
            :fallback-icon="node.fallback_icon"
        />
        <WidgetGallery
            v-else-if="node.type === 'gallery'"
            :node="node"
            :context="context"
        />
        <WidgetVideo
            v-else-if="node.type === 'video'"
            :video-id="value"
            :provider="node.provider"
            :resource-id="node.resource_id"
            :stream-url="context.videoStreamUrl"
            :playback-loader="context.playbackLoader"
            :context-key="context.playbackContextKey"
            :label="node.label"
            :title="node.title?.startsWith('$') ? resolveWidgetPath(node.title, context) : node.title"
            :description="node.description?.startsWith('$') ? resolveWidgetPath(node.description, context) : node.description"
            :duration-seconds="resolveWidgetPath(node.duration, context)"
            :initial-position="resolveWidgetPath(node.resume_position, context)"
            :poster-resource-id="node.poster_resource_id"
            :poster-item="node.poster_item ? resolveWidgetPath(node.poster_item, context) : value"
            :poster-context="context"
            @playback-event="event => node.progress_action_id && context.playbackEvent?.(node.progress_action_id, event, context.playbackContextKey)"
        />
        <WidgetPdf
            v-else-if="node.type === 'pdf'"
            :resource-id="node.resource_id"
            :label="node.label"
            :allow-download="node.allow_download"
            :load-resource="context.resourceLoader"
        />
        <template v-else-if="node.type === 'file'"
            ><a
                v-if="resourceUrl"
                :href="resourceUrl"
                :download="node.label || 'widget-resource'"
                class="text-primary underline"
                >{{ node.label || "Download file" }}</a
            >
            <p v-else role="status" class="text-sm text-muted">
                {{ resourceError || "File unavailable" }}
            </p></template
        >
        <figure v-else-if="node.type === 'chart'">
            <figcaption class="block text-xs text-muted">
                {{ node.label || "Bar chart" }}
            </figcaption>
            <p v-if="!bars.length" class="text-sm text-muted">No chart data</p>
            <div
                v-else
                aria-hidden="true"
                class="max-h-64 space-y-1 overflow-auto text-xs"
            >
                <div
                    v-for="(bar, index) in bars"
                    :key="index"
                    class="grid grid-cols-[minmax(4rem,8rem)_1fr_auto] items-center gap-2"
                >
                    <span class="truncate">{{ bar.label }}</span
                    ><span class="h-3 rounded bg-elevated"
                        ><span
                            class="block h-full rounded bg-primary"
                            :style="{ width: `${bar.width}%` }" /></span
                    ><span class="tabular-nums">{{ bar.value }}</span>
                </div>
            </div>
            <ul v-if="bars.length" class="sr-only">
                <li v-for="(bar, index) in bars" :key="index">
                    {{ bar.label }}: {{ bar.value }}
                </li>
            </ul>
        </figure>
        <WidgetCollection
            v-else-if="node.type === 'list' || node.type === 'table'"
            :node="node"
            :context="context"
            :busy="busy"
            :depth="depth"
            @action="(id, payload, item) => emit('action', id, payload, item)"
            @input="(id, payload) => emit('input', id, payload)"
        />
        <template v-else-if="node.type === 'logs'">
            <span v-if="node.label" class="block text-xs text-muted">{{
                node.label
            }}</span>
            <p v-if="!items.length" class="text-sm text-muted">No items</p>
            <div
                v-else
                :class="
                    node.type === 'logs'
                        ? 'max-h-64 overflow-auto font-mono text-xs'
                        : 'max-h-72 overflow-auto text-sm'
                "
            >
                <div
                    v-for="(item, index) in items"
                    :key="index"
                    class="border-b border-default py-1 break-words"
                >
                    <template v-if="node.children?.length"
                        ><WidgetNode
                            v-for="(child, childIndex) in node.children"
                            :key="child.id || childIndex"
                            :node="child"
                            :context="{ ...context, item }"
                            :busy="busy"
                            :depth="depth + 1"
                            @action="
                                (id, payload, selectedItem) =>
                                    emit('action', id, payload, selectedItem)
                            "
                            @input="
                                (id, payload) => emit('input', id, payload)
                            "
                    /></template>
                    <span v-else>{{ widgetText(item) }}</span>
                </div>
            </div>
        </template>
        <button
            v-else-if="node.type === 'button'"
            type="button"
            class="rounded-md border border-default px-3 py-1.5 text-sm hover:bg-elevated disabled:opacity-50"
            :disabled="busy"
            @click="emitAction(node.action_id)"
        >
            <UIcon v-if="node.icon" :name="node.icon" class="mr-1 inline-block size-4 align-[-0.1em]" aria-hidden="true" />{{ node.label || "Run" }}
        </button>
        <label
            v-else-if="node.type === 'select'"
            class="flex flex-col gap-1 text-sm"
            ><span>{{ node.label || "Select" }}</span
            ><select
                class="rounded-md border border-default bg-default px-2 py-1.5"
                :disabled="busy || !options.length"
                :value="value == null ? '' : String(value)"
                @change="changeSelect"
            >
                <option value="" disabled>
                    {{ node.placeholder || "Choose an option" }}
                </option>
                <option
                    v-for="(option, index) in options"
                    :key="index"
                    :value="field(option, node.option_value)"
                >
                    {{ field(option, node.option_label) }}
                </option>
            </select></label
        >
        <label
            v-else-if="node.type === 'choice'"
            class="flex flex-col gap-1 text-sm"
            ><span>{{ node.label || "Choose" }}</span
            ><select
                class="rounded-md border border-default bg-default px-2 py-1.5"
                :disabled="busy || !options.length"
                :value="node.id ? String(context.state[node.id] ?? '') : ''"
                @change="changeChoice"
            >
                <option value="" disabled>
                    {{ node.placeholder || "Choose an option" }}
                </option>
                <option
                    v-for="(option, index) in options"
                    :key="index"
                    :value="field(option, node.option_value)"
                >
                    {{ field(option, node.option_label) }}
                </option>
            </select></label
        >
        <label
            v-else-if="node.type === 'input'"
            class="flex flex-col gap-1 text-sm"
            ><span>{{ node.label || "Search" }}</span
            ><input
                type="search"
                class="rounded-md border border-default bg-default px-2 py-1.5"
                :placeholder="node.placeholder || ''"
                :value="node.id ? String(context.state[node.id] ?? '') : ''"
                :disabled="busy"
                maxlength="512"
                @input="
                    node.id &&
                    emit(
                        'input',
                        node.id,
                        ($event.target as HTMLInputElement).value,
                    )
                "
                @keyup.enter="
                    emitAction(
                        node.action_id,
                        node.id ? context.state[node.id] : undefined,
                    )
                "
        /></label>
        <label
            v-else-if="node.type === 'date'"
            class="flex flex-col gap-1 text-sm"
            ><span>{{ node.label || "Date" }}</span
            ><input
                type="date"
                class="rounded-md border border-default bg-default px-2 py-1.5"
                :value="node.id ? String(context.state[node.id] ?? '') : ''"
                :disabled="busy"
                @change="
                    node.id &&
                        emit(
                            'input',
                            node.id,
                            ($event.target as HTMLInputElement).value,
                        );
                    emitAction(
                        node.action_id,
                        ($event.target as HTMLInputElement).value,
                    );
                "
        /></label>
        <form
            v-else-if="node.type === 'form'"
            class="space-y-3 rounded-lg border border-default p-3"
            @submit.prevent="emitAction(node.action_id)"
        >
            <h3 v-if="node.label" class="font-medium">{{ node.label }}</h3>
            <WidgetNode
                v-for="(child, index) in (node.children ?? []).slice(0, 128)"
                :key="child.id || index"
                :node="child"
                :context="context"
                :busy="busy"
                :depth="depth + 1"
                @action="
                    (id, payload, item) => emit('action', id, payload, item)
                "
                @input="(id, payload) => emit('input', id, payload)"
            /><button
                type="submit"
                class="rounded-md border border-default px-3 py-1.5 text-sm disabled:opacity-50"
                :disabled="busy"
            >
                {{ node.text || "Submit" }}
            </button>
        </form>
        <label
            v-else-if="node.type === 'toggle'"
            class="inline-flex items-center gap-2 text-sm"
            ><input
                type="checkbox"
                :checked="Boolean(value)"
                :disabled="busy"
                @change="changeToggle"
            />{{ node.label || "Toggle" }}</label
        >
        <label
            v-else-if="node.type === 'slider'"
            class="flex flex-col gap-1 text-sm"
            ><span>{{ node.label || "Value" }}: {{ display }}</span
            ><input
                type="range"
                :min="min"
                :max="max"
                :value="Number.isFinite(numeric) ? numeric : min"
                :disabled="busy"
                @change="changeSlider"
        /></label>
        <p v-else class="text-sm text-muted">
            Unsupported widget element: {{ node.type }}
        </p>
    </div>
</template>
