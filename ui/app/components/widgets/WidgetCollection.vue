<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import type { WidgetContext, WidgetNode } from "~/types/widgets";
import {
    resolveWidgetPath,
    widgetColumns,
    widgetRows,
    widgetText,
} from "~/types/widgets";
import RenderedWidgetNode from "./WidgetNode.vue";

const props = defineProps<{
    node: WidgetNode;
    context: WidgetContext;
    busy?: boolean;
    depth: number;
}>();
const emit = defineEmits<{
    action: [id: string, value?: unknown, item?: unknown];
    input: [id: string, value: string];
}>();
const collection = ref<HTMLElement | null>(null);
const filterTerm = ref("");
const sortField = ref("");
const sortDirection = ref<"asc" | "desc">("asc");
const selectedKey = ref("");
const page = ref(0);
const cursorHistory = ref<string[]>([]);
const pageSize = computed(() =>
    Math.min(100, Math.max(1, props.node.page_size || 25)),
);
const rawValue = computed(() =>
    resolveWidgetPath(props.node.items, props.context),
);
const allRows = computed(() => widgetRows(rawValue.value, 1000));
const capped = computed(
    () => Array.isArray(rawValue.value) && rawValue.value.length > 1000,
);
const sourceId = computed(
    () =>
        /^\$sources\.([A-Za-z_][A-Za-z0-9_]*)/.exec(
            props.node.items || "",
        )?.[1] || "",
);
const status = computed(() => props.context.status?.[sourceId.value] || "");
const error = computed(() => props.context.errors?.[sourceId.value] || "");
const cursorMode = computed(() =>
    Boolean(props.node.id && props.node.next_cursor),
);
const nextCursor = computed(() =>
    props.node.next_cursor
        ? resolveWidgetPath(props.node.next_cursor, props.context)
        : undefined,
);
const columns = computed(() => widgetColumns(allRows.value));
const sortedRows = computed(() => {
    const query = filterTerm.value.trim().toLocaleLowerCase().slice(0, 128);
    const fields = (props.node.filter_fields ?? []).slice(0, 8);
    const rows = allRows.value.map((item, index) => ({ item, index }));
    const filtered =
        query && fields.length
            ? rows.filter(({ item }) =>
                  fields.some((field) =>
                      fieldValue(item, field)
                          .toLocaleLowerCase()
                          .includes(query),
                  ),
              )
            : rows;
    const field = sortField.value;
    if (!field || !(props.node.sort_fields ?? []).includes(field))
        return filtered;
    const collator = new Intl.Collator(undefined, {
        numeric: true,
        sensitivity: "base",
    });
    return filtered.sort((a, b) => {
        const comparison = collator.compare(
            fieldValue(a.item, field),
            fieldValue(b.item, field),
        );
        return (
            (sortDirection.value === "desc" ? -comparison : comparison) ||
            a.index - b.index
        );
    });
});
const pageCount = computed(() =>
    Math.max(1, Math.ceil(sortedRows.value.length / pageSize.value)),
);
const visibleRows = computed(() =>
    sortedRows.value.slice(
        cursorMode.value ? 0 : page.value * pageSize.value,
        (cursorMode.value ? 0 : page.value * pageSize.value) + pageSize.value,
    ),
);
const selectedItem = computed(
    () =>
        sortedRows.value.find(
            (row) => keyOf(row.item, row.index) === selectedKey.value,
        )?.item,
);
const hasSelection = computed(() =>
    Boolean(props.node.selectable || props.node.detail || props.node.action_id),
);
watch([filterTerm, sortField, sortDirection], () => {
    page.value = 0;
});
watch(pageCount, (count) => {
    if (page.value >= count) page.value = count - 1;
});
const layout = computed(() => {
    if (props.node.type !== "list") return "list";

    switch (props.node.variant) {
        case "grid":
            return "grid";
        case "carousel":
            return "carousel";
        default:
            return "list";
    }
});
const collectionClass = computed(() => {
    switch (layout.value) {
        case "grid":
            return "widget-collection-grid";
        case "carousel":
            return "widget-collection-carousel";
        default:
            return "max-h-80 overflow-auto rounded border border-default";
    }
});

const itemClass = computed(() => {
    switch (layout.value) {
        case "grid":
        case "carousel":
            return "widget-collection-card min-w-0 rounded-xl border border-default bg-default p-2.5 shadow-sm transition-colors hover:border-primary/40";
        default:
            return "border-b border-default p-2 last:border-b-0";
    }
});
function fieldValue(item: unknown, field: string): string {
    if (!item || typeof item !== "object" || Array.isArray(item)) return "";
    return widgetText((item as Record<string, unknown>)[field] ?? "").slice(
        0,
        512,
    );
}
function keyOf(item: unknown, index: number): string {
    const key = props.node.item_key
        ? fieldValue(item, props.node.item_key)
        : "";
    return key && key !== "Unavailable" ? key.slice(0, 128) : `row-${index}`;
}
function rowLabel(item: unknown, index: number): string {
    for (const field of [
        props.node.caption_field,
        "name",
        "title",
        "label",
        props.node.item_key,
    ]) {
        if (!field) continue;

        const value = fieldValue(item, field);

        if (value && value !== "Unavailable") {
            return value.slice(0, 80);
        }
    }

    return `item ${index + 1}`;
}
function selectRow(item: unknown, index: number) {
    selectedKey.value = keyOf(item, index);
    const actionKey = props.node.item_key
        ? fieldValue(item, props.node.item_key)
        : "";
    if (
        props.node.action_id &&
        !props.busy &&
        actionKey &&
        actionKey.length <= 128
    )
        emit("action", props.node.action_id, actionKey, item);
}
function returnToCollection() {
    const key = selectedKey.value;
    selectedKey.value = "";
    nextTick(() => {
        const index = visibleRows.value.findIndex(
            (row) => keyOf(row.item, row.index) === key,
        );
        const row = index < 0 ? null : collection.value?.querySelector<HTMLButtonElement>(
            `[data-row-index="${index}"]`,
        );
        (row ?? collection.value)?.focus();
    });
}
function moveRow(event: KeyboardEvent, index: number) {
    let next = index;

    const horizontal = layout.value !== "list";

    if (
        event.key === "ArrowDown" ||
        (horizontal && event.key === "ArrowRight")
    ) {
        next++;
    } else if (
        event.key === "ArrowUp" ||
        (horizontal && event.key === "ArrowLeft")
    ) {
        next--;
    } else if (event.key === "Home") {
        next = 0;
    } else if (event.key === "End") {
        next = visibleRows.value.length - 1;
    } else {
        return;
    }

    event.preventDefault();

    next = Math.max(
        0,
        Math.min(visibleRows.value.length - 1, next),
    );

    nextTick(() =>
        collection.value
            ?.querySelector<HTMLButtonElement>(
                `[data-row-index="${next}"]`,
            )
            ?.focus(),
    );
}
function nextPage() {
    if (cursorMode.value) {
        if (
            !props.node.id ||
            typeof nextCursor.value !== "string" ||
            !nextCursor.value ||
            nextCursor.value.length > 512
        )
            return;
        cursorHistory.value.push(
            String(props.context.state[props.node.id] ?? ""),
        );
        emit("input", props.node.id, nextCursor.value);
    } else page.value = Math.min(pageCount.value - 1, page.value + 1);
}
function previousPage() {
    if (cursorMode.value) {
        if (!props.node.id || !cursorHistory.value.length) return;
        emit("input", props.node.id, cursorHistory.value.pop() || "");
    } else page.value = Math.max(0, page.value - 1);
}
</script>

<template>
    <section
        ref="collection"
        tabindex="-1"
        class="min-w-0 space-y-2"
        :aria-label="
            node.label ||
            (node.type === 'table' ? 'Results table' : 'Results list')
        "
    >
        <div
            v-if="node.filter_fields?.length || node.sort_fields?.length"
            class="flex flex-wrap items-end gap-2 text-xs"
        >
            <label
                v-if="node.filter_fields?.length"
                class="flex min-w-40 flex-col gap-1"
                ><span>Filter {{ node.label || "items" }}</span
                ><input
                    v-model="filterTerm"
                    type="search"
                    maxlength="128"
                    class="rounded border border-default bg-default px-2 py-1"
                    :disabled="busy"
            /></label>
            <label v-if="node.sort_fields?.length" class="flex flex-col gap-1"
                ><span>Sort {{ node.label || "items" }}</span
                ><select
                    v-model="sortField"
                    class="rounded border border-default bg-default px-2 py-1"
                    :disabled="busy"
                >
                    <option value="">Original order</option>
                    <option
                        v-for="field in node.sort_fields.slice(0, 8)"
                        :key="field"
                        :value="field"
                    >
                        {{ field }}
                    </option>
                </select></label
            >
            <button
                v-if="sortField"
                type="button"
                class="rounded border border-default px-2 py-1"
                :aria-label="`Sort ${sortDirection === 'asc' ? 'descending' : 'ascending'}`"
                @click="
                    sortDirection = sortDirection === 'asc' ? 'desc' : 'asc'
                "
            >
                {{ sortDirection === "asc" ? "Ascending" : "Descending" }}
            </button>
        </div>
        <p
            v-if="status === 'loading' && !allRows.length"
            role="status"
            class="text-sm text-muted"
        >
            Loading {{ node.label || "items" }}…
        </p>
        <p
            v-else-if="
                (status === 'error' || status === 'permission_denied') &&
                !allRows.length
            "
            role="alert"
            class="text-sm text-error"
        >
            {{ error || "Items unavailable." }}
        </p>
        <p
            v-else-if="!visibleRows.length"
            role="status"
            class="text-sm text-muted"
        >
            {{ filterTerm ? "No matching items." : "No items." }}
        </p>
        <p
            v-if="(status === 'stale' || status === 'error') && allRows.length"
            role="status"
            class="text-xs text-muted"
        >
            Showing saved results. {{ error }}
        </p>
        <div
            v-if="visibleRows.length && node.type === 'table'"
            class="max-h-80 overflow-auto rounded border border-default"
        >
            <table class="w-full min-w-max text-left text-sm">
                <caption class="sr-only">
                    {{
                        node.label || "Results table"
                    }}
                </caption>
                <thead class="sticky top-0 bg-default">
                    <tr>
                        <th v-if="hasSelection" scope="col" class="px-2 py-1">
                            Select
                        </th>
                        <th
                            v-for="column in columns"
                            :key="column"
                            scope="col"
                            class="px-2 py-1 font-medium"
                        >
                            {{ column }}
                        </th>
                        <th
                            v-if="node.children?.length"
                            scope="col"
                            class="px-2 py-1"
                        >
                            Actions
                        </th>
                    </tr>
                </thead>
                <tbody>
                    <tr
                        v-for="(row, index) in visibleRows"
                        :key="keyOf(row.item, row.index)"
                        class="border-t border-default"
                    >
                        <td v-if="hasSelection" class="px-2 py-1">
                            <button
                                type="button"
                                :data-row-index="index"
                                :aria-label="`Select ${rowLabel(row.item, row.index)}`"
                                :aria-pressed="
                                    selectedKey === keyOf(row.item, row.index)
                                "
                                class="rounded border border-default px-2 py-1 focus-visible:outline-2 focus-visible:outline-primary"
                                @click="selectRow(row.item, row.index)"
                                @keydown="moveRow($event, index)"
                            >
                                Select
                            </button>
                        </td>
                        <td
                            v-for="column in columns"
                            :key="column"
                            class="px-2 py-1 break-words"
                        >
                            {{
                                column === "Value"
                                    ? widgetText(row.item)
                                    : fieldValue(row.item, column)
                            }}
                        </td>
                        <td v-if="node.children?.length" class="px-2 py-1">
                            <RenderedWidgetNode
                                v-for="(child, childIndex) in node.children"
                                :key="child.id || childIndex"
                                :node="child"
                                :context="{ ...context, item: row.item }"
                                :busy="busy"
                                :depth="depth + 1"
                                @action="
                                    (id, payload, item) =>
                                        emit('action', id, payload, item)
                                "
                                @input="
                                    (id, payload) => emit('input', id, payload)
                                "
                            />
                        </td>
                    </tr>
                </tbody>
            </table>
        </div>
        <ul
            v-else-if="visibleRows.length"
            class="text-sm"
            :class="collectionClass"
            :aria-label="node.label || 'Results list'"
        >
            <li
                v-for="(row, index) in visibleRows"
                :key="keyOf(row.item, row.index)"
                :class="itemClass"
            >
                <button
                    v-if="hasSelection"
                    type="button"
                    :data-row-index="index"
                    :aria-label="`Select ${rowLabel(row.item, row.index)}`"
                    :aria-pressed="selectedKey === keyOf(row.item, row.index)"
                    class="mb-1 rounded border border-default px-2 py-1 focus-visible:outline-2 focus-visible:outline-primary"
                    @click="selectRow(row.item, row.index)"
                    @keydown="moveRow($event, index)"
                >
                    Select</button
                ><template v-if="node.children?.length"
                    ><RenderedWidgetNode
                        v-for="(child, childIndex) in node.children"
                        :key="child.id || childIndex"
                        :node="child"
                        :context="{ ...context, item: row.item }"
                        :busy="busy"
                        :depth="depth + 1"
                        @action="
                            (id, payload, item) =>
                                emit('action', id, payload, item)
                        "
                        @input="
                            (id, payload) => emit('input', id, payload)
                        " /></template
                ><span v-else>{{ widgetText(row.item) }}</span>
            </li>
        </ul>
        <div
            v-if="visibleRows.length || cursorHistory.length"
            class="flex flex-wrap items-center justify-between gap-2 text-xs"
        >
            <p role="status" aria-live="polite">
                {{
                    cursorMode
                        ? `Showing ${visibleRows.length} items`
                        : `Showing ${sortedRows.length ? page * pageSize + 1 : 0}–${Math.min((page + 1) * pageSize, sortedRows.length)} of ${sortedRows.length} items`
                }}{{ capped ? " (first 1000 loaded)" : "" }}
            </p>
            <div class="flex gap-1">
                <button
                    type="button"
                    aria-label="Previous page"
                    class="rounded border border-default px-2 py-1 disabled:opacity-50"
                    :disabled="
                        busy ||
                        (cursorMode ? !cursorHistory.length : page === 0)
                    "
                    @click="previousPage"
                >
                    Previous</button
                ><button
                    type="button"
                    aria-label="Next page"
                    class="rounded border border-default px-2 py-1 disabled:opacity-50"
                    :disabled="
                        busy ||
                        (cursorMode
                            ? typeof nextCursor !== 'string' || !nextCursor
                            : page >= pageCount - 1)
                    "
                    @click="nextPage"
                >
                    Next
                </button>
            </div>
        </div>
        <section
            v-if="node.detail && selectedItem !== undefined"
            class="rounded border border-default bg-elevated p-3"
            :aria-label="`${node.label || 'Item'} details`"
        >
            <div class="mb-2 flex items-center gap-2">
                <button
                    type="button"
                    class="rounded border border-default px-2 py-1 text-xs focus-visible:outline-2 focus-visible:outline-primary"
                    :aria-label="`Back to ${node.label || 'items'}`"
                    @click="returnToCollection"
                >
                    Back to {{ node.label || "items" }}
                </button>
                <h3 class="font-medium">Details</h3>
            </div>
            <RenderedWidgetNode
                :node="node.detail"
                :context="{ ...context, item: selectedItem }"
                :busy="busy"
                :depth="depth + 1"
                @action="
                    (id, payload, item) => emit('action', id, payload, item)
                "
                @input="(id, payload) => emit('input', id, payload)"
            />
        </section>
    </section>
</template>

<style scoped>
.widget-collection-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 140px), 1fr));
    gap: 0.75rem;
    align-items: stretch;
}

.widget-collection-card {
    display: flex;
    height: 100%;
    flex-direction: column;
    gap: 0.5rem;
}

.widget-collection-card :deep(.widget-media-title) {
    min-height: 2.5em;
    line-height: 1.25;
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    overflow: hidden;
}

.widget-collection-card :deep(.widget-media-title > span:last-child) {
    font-size: 0.875rem;
}

.widget-collection-carousel {
    display: grid;
    grid-auto-flow: column;
    grid-auto-columns: clamp(140px, 42%, 240px);
    gap: 0.75rem;
    overflow-x: auto;
    overscroll-behavior-inline: contain;
    scroll-snap-type: x proximity;
    padding-bottom: 0.5rem;
}

.widget-collection-carousel > li {
    scroll-snap-align: start;
}
</style>
