<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { WidgetContext, WidgetNode } from "~/types/widgets";
import { resolveWidgetPath, widgetRows } from "~/types/widgets";
import WidgetGalleryImage from "./WidgetGalleryImage.vue";

const props = defineProps<{ node: WidgetNode; context: WidgetContext }>();
const mode = computed(() =>
    props.node.variant === "carousel" || props.node.variant === "grid"
        ? props.node.variant
        : "reader",
);
const rawItems = computed(() =>
    resolveWidgetPath(props.node.items, props.context),
);
const pages = computed(() => {
    const seen = new Set<string>();
    return widgetRows(rawItems.value, 1000).flatMap((value, index) => {
        if (!value || typeof value !== "object" || Array.isArray(value))
            return [];
        const item = value as Record<string, unknown>;
        const key = item[props.node.item_key || ""];
        if (
            (typeof key !== "string" && typeof key !== "number") ||
            !String(key).trim() ||
            String(key).length > 128 ||
            seen.has(String(key))
        )
            return [];
        seen.add(String(key));
        const caption = props.node.caption_field
            ? item[props.node.caption_field]
            : undefined;
        return [
            {
                id: String(key),
                label:
                    typeof caption === "string" || typeof caption === "number"
                        ? String(caption).slice(0, 160)
                        : `Page ${index + 1}`,
            },
        ];
    });
});
const selectedId = ref("");
const gridOpen = ref(false);
const index = computed(() =>
    Math.max(
        0,
        pages.value.findIndex((page) => page.id === selectedId.value),
    ),
);
const current = computed(() => pages.value[index.value]);
const gridPage = ref(0);
const gridSize = computed(() =>
    Math.min(12, Math.max(1, props.node.page_size || 8)),
);
const gridCount = computed(() =>
    Math.max(1, Math.ceil(pages.value.length / gridSize.value)),
);
const gridItems = computed(() =>
    pages.value.slice(
        gridPage.value * gridSize.value,
        (gridPage.value + 1) * gridSize.value,
    ),
);
const zoom = ref(100);
watch(
    pages,
    (next) => {
        if (!next.some((page) => page.id === selectedId.value))
            selectedId.value = next[0]?.id || "";
        gridPage.value = Math.min(
            gridPage.value,
            Math.max(0, Math.ceil(next.length / gridSize.value) - 1),
        );
    },
    { immediate: true },
);
function select(offset: number) {
    selectedId.value =
        pages.value[
            Math.max(0, Math.min(pages.value.length - 1, index.value + offset))
        ]?.id || "";
}
function onKeydown(event: KeyboardEvent) {
    if (event.key === "ArrowRight") select(1);
    else if (event.key === "ArrowLeft") select(-1);
    else if (event.key === "Home") selectedId.value = pages.value[0]?.id || "";
    else if (event.key === "End")
        selectedId.value = pages.value[pages.value.length - 1]?.id || "";
    else return;
    event.preventDefault();
}
</script>

<template>
    <section
        class="min-w-0 space-y-3"
        :aria-label="node.label || 'Image gallery'"
    >
        <header class="flex flex-wrap items-center justify-between gap-2">
            <h3 class="font-medium text-highlighted">
                {{ node.label || (mode === "reader" ? "Reader" : "Gallery") }}
            </h3>
            <span
                v-if="pages.length && (mode !== 'grid' || gridOpen)"
                class="text-xs tabular-nums text-muted"
                >{{ index + 1 }} / {{ pages.length }}</span
            >
        </header>
        <p v-if="!pages.length" role="status" class="text-sm text-muted">
            {{
                context.status?.[(node.items || "").split(".")[1] || ""] ===
                "loading"
                    ? "Loading pages…"
                    : "No pages available."
            }}
        </p>
        <template v-else-if="mode === 'grid' && !gridOpen">
            <div class="grid grid-cols-2 gap-3 sm:grid-cols-3">
                <div
                    v-for="(page, pageIndex) in gridItems"
                    :key="page.id"
                    class="min-w-0 space-y-1 rounded-lg border border-default p-1"
                >
                    <WidgetGalleryImage
                        :resource-id="node.resource_id!"
                        :item-id="page.id"
                        :alt="page.label"
                        :context="context"
                    />

                    <button
                        type="button"
                        class="w-full truncate rounded p-2 text-left text-xs hover:bg-elevated focus-visible:outline-2 focus-visible:outline-primary"
                        :aria-label="`Open ${page.label}`"
                        @click="
                            selectedId = page.id;
                            gridOpen = true;
                        "
                    >
                        {{
                            page.label ||
                            `Page ${gridPage * gridSize + pageIndex + 1}`
                        }}
                    </button>
                </div>
            </div>
            <div class="flex items-center justify-between gap-2 text-xs">
                <span>Page {{ gridPage + 1 }} of {{ gridCount }}</span>
                <div class="flex gap-2">
                    <button
                        type="button"
                        class="rounded border border-default px-2 py-1 disabled:opacity-50"
                        :disabled="gridPage === 0"
                        @click="gridPage--"
                    >
                        Previous</button
                    ><button
                        type="button"
                        class="rounded border border-default px-2 py-1 disabled:opacity-50"
                        :disabled="gridPage >= gridCount - 1"
                        @click="gridPage++"
                    >
                        Next
                    </button>
                </div>
            </div>
        </template>
        <template v-else>
            <button
                v-if="mode === 'grid'"
                type="button"
                class="rounded border border-default px-2 py-1 text-xs"
                @click="gridOpen = false"
            >
                Back to gallery
            </button>
            <div
                data-gallery-reader
                tabindex="0"
                class="rounded-lg focus-visible:outline-2 focus-visible:outline-primary"
                @keydown="onKeydown"
            >
                <WidgetGalleryImage
                    v-if="current"
                    :key="current.id"
                    :resource-id="node.resource_id!"
                    :item-id="current.id"
                    :alt="current.label"
                    :context="context"
                    :reader="mode === 'reader' || gridOpen"
                    :zoom="zoom"
                />
            </div>
            <p v-if="current" class="text-center text-sm text-muted">
                {{ current.label }}
            </p>
            <div
                class="flex flex-wrap items-center justify-between gap-2 text-xs"
            >
                <button
                    type="button"
                    class="rounded border border-default px-3 py-1.5 disabled:opacity-50"
                    :disabled="index === 0"
                    @click="select(-1)"
                >
                    Previous
                </button>
                <div
                    v-if="mode === 'reader' || gridOpen"
                    class="flex items-center gap-2"
                >
                    <button
                        type="button"
                        class="rounded border border-default px-2 py-1 disabled:opacity-50"
                        aria-label="Zoom out"
                        :disabled="zoom <= 50"
                        @click="zoom = Math.max(50, zoom - 25)"
                    >
                        −</button
                    ><span class="tabular-nums">{{ zoom }}%</span
                    ><button
                        type="button"
                        class="rounded border border-default px-2 py-1 disabled:opacity-50"
                        aria-label="Zoom in"
                        :disabled="zoom >= 200"
                        @click="zoom = Math.min(200, zoom + 25)"
                    >
                        +
                    </button>
                </div>
                <button
                    type="button"
                    class="rounded border border-default px-3 py-1.5 disabled:opacity-50"
                    :disabled="index >= pages.length - 1"
                    @click="select(1)"
                >
                    Next
                </button>
            </div>
            <label
                v-if="pages.length > 2"
                class="flex items-center gap-2 text-xs"
                ><span>Go to page</span
                ><select
                    class="min-w-0 max-w-48 rounded border border-default bg-default px-2 py-1"
                    :value="current?.id"
                    @change="
                        selectedId = ($event.target as HTMLSelectElement).value
                    "
                >
                    <option
                        v-for="(page, pageIndex) in pages"
                        :key="page.id"
                        :value="page.id"
                    >
                        {{ pageIndex + 1 }} · {{ page.label }}
                    </option>
                </select></label
            >
        </template>
    </section>
</template>
