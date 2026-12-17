<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";

import type {
    WidgetParameterSelector,
    WidgetSelectorOption,
    WidgetSelectorResponse,
} from "~/types/widgets";

const props = defineProps<{
    modelValue?: string;
    selector: WidgetParameterSelector;
    disabled?: boolean;
    loadOptions: (
        query: string,
        signal: AbortSignal,
    ) => Promise<WidgetSelectorResponse>;
}>();

const emit = defineEmits<{
    "update:modelValue": [value: string];
}>();

const query = ref("");
const options = ref<WidgetSelectorOption[]>([]);
const selectedOption = ref<WidgetSelectorOption>();
const loading = ref(false);
const error = ref("");
const truncated = ref(false);
const opened = ref(false);

let controller: AbortController | undefined;
let timer: ReturnType<typeof setTimeout> | undefined;
let generation = 0;
let requestedKey: string | undefined;
let completedKey: string | undefined;
let retryRequired = false;
const selectorKey = computed(() => JSON.stringify(props.selector));

const remoteSearch = computed(() =>
    Object.values(props.selector.arguments ?? {}).some(
        (value) => value === "$query",
    ),
);

const normalizedQuery = computed(() => query.value.trim());

const effectiveQuery = computed(() =>
    remoteSearch.value ? normalizedQuery.value : "",
);

const requestKey = computed(() =>
    JSON.stringify([selectorKey.value, effectiveQuery.value]),
);

const minimumQueryLength = computed(() => props.selector.min_query_length ?? 0);

const debounce = computed(() => props.selector.debounce_ms ?? 300);

const queryReady = computed(
    () =>
        !remoteSearch.value ||
        Array.from(normalizedQuery.value).length >= minimumQueryLength.value,
);

const items = computed(() => {
    const searchText = normalizedQuery.value.toLowerCase();

    const result =
        remoteSearch.value || !searchText
            ? [...options.value]
            : options.value.filter((item) =>
                  [item.label, item.description ?? "", item.value]
                      .join(" ")
                      .toLowerCase()
                      .includes(searchText),
              );

    if (
        selectedOption.value &&
        !result.some((item) => item.value === selectedOption.value?.value)
    ) {
        result.unshift(selectedOption.value);
    }

    return result;
});

const selectedValue = computed({
    get: () => props.modelValue || undefined,
    set: (selection: string | WidgetSelectorOption | undefined) => {
        const value = typeof selection === "object" ? selection?.value : selection;
        selectedOption.value =
            items.value.find((item) => item.value === value) ??
            options.value.find((item) => item.value === value) ??
            (value ? { value, label: value } : undefined);
        emit("update:modelValue", value ?? "");
    },
});

function cancelSearch() {
    generation++;

    if (timer !== undefined) {
        clearTimeout(timer);
        timer = undefined;
    }

    controller?.abort();
    controller = undefined;
    requestedKey = undefined;
    loading.value = false;
}

async function search() {
    if (!opened.value || props.disabled || !queryReady.value || retryRequired) {
        return;
    }

    const key = requestKey.value;

    if (requestedKey === key) {
        return;
    }

    cancelSearch();

    if (completedKey === key) {
        return;
    }

    const currentGeneration = generation;
    const currentController = new AbortController();
    const currentQuery = effectiveQuery.value;

    controller = currentController;
    requestedKey = key;
    loading.value = true;
    error.value = "";

    try {
        const response = await props.loadOptions(
            currentQuery,
            currentController.signal,
        );

        if (
            currentController.signal.aborted ||
            currentGeneration !== generation ||
            key !== requestKey.value
        ) {
            return;
        }

        options.value = response.options;
        truncated.value = response.truncated;
        completedKey = key;

        const selected = response.options.find(
            (item) => item.value === props.modelValue,
        );

        if (selected) {
            selectedOption.value = selected;
        }
    } catch (err) {
        if (
            currentController.signal.aborted ||
            currentGeneration !== generation ||
            key !== requestKey.value
        ) {
            return;
        }

        const apiError = err as {
            statusCode?: number;
            status?: number;
            response?: { status?: number };
        };

        const status =
            apiError.statusCode ?? apiError.status ?? apiError.response?.status;

        retryRequired = true;
        completedKey = undefined;
        options.value = [];
        truncated.value = false;

        if (status === 429) {
            error.value = "Too many requests. Wait a moment before retrying.";
        } else if (status === 401 || status === 403) {
            error.value = "Authorization required to load options.";
        } else if (status === 404) {
            error.value =
                "Selector unavailable. Refresh your connected devices.";
        } else if (status === 502 || status === 503 || status === 504) {
            error.value = "The plugin is temporarily unavailable.";
        } else {
            error.value = "Unable to load available options.";
        }
    } finally {
        if (currentGeneration === generation) {
            loading.value = false;
            controller = undefined;
            requestedKey = undefined;
        }
    }
}

function scheduleSearch(immediate = false) {
    if (!opened.value || props.disabled || !queryReady.value || retryRequired) {
        cancelSearch();
        return;
    }

    const key = requestKey.value;

    if (requestedKey === key) {
        return;
    }

    // Cancel obsolete requests before checking cached results.
    cancelSearch();

    if (completedKey === key) {
        return;
    }

    options.value = [];
    truncated.value = false;
    completedKey = undefined;
    error.value = "";
    loading.value = true;

    if (immediate) {
        void search();
        return;
    }

    requestedKey = key;

    timer = setTimeout(() => {
        timer = undefined;
        requestedKey = undefined;

        if (key === requestKey.value) {
            void search();
        }
    }, debounce.value);
}

function retrySearch() {
    cancelSearch();

    retryRequired = false;
    completedKey = undefined;
    error.value = "";

    opened.value = true;
    scheduleSearch(true);
}

watch(
    [opened, effectiveQuery, selectorKey, () => props.disabled],
    (
        [isOpen, currentQuery, currentSelector, disabled],
        [wasOpen, previousQuery, previousSelector, wasDisabled],
    ) => {
        const selectorChanged = currentSelector !== previousSelector;

        if (selectorChanged) {
            cancelSearch();

            completedKey = undefined;
            retryRequired = false;

            options.value = [];
            truncated.value = false;
            error.value = "";

            selectedOption.value = props.modelValue
                ? {
                      value: props.modelValue,
                      label: props.modelValue,
                  }
                : undefined;
        }

        if (!isOpen || disabled) {
            cancelSearch();
            return;
        }

        if (!wasOpen || wasDisabled || selectorChanged) {
            scheduleSearch(true);
            return;
        }

        if (currentQuery !== previousQuery) {
            scheduleSearch();
        }
    },
    { flush: "post" },
);

watch(
    () => props.modelValue,
    (value) => {
        if (selectedOption.value?.value === value) {
            return;
        }

        selectedOption.value =
            items.value.find((item) => item.value === value) ??
            (value ? { value, label: value } : undefined);
    },
    { immediate: true },
);

onBeforeUnmount(cancelSearch);
</script>

<template>
    <div class="min-w-0 space-y-2">
        <UInputMenu
            v-model="selectedValue"
            v-model:search-term="query"
            v-model:open="opened"
            :items="items"
            :loading="loading"
            :disabled="disabled"
            :ignore-filter="true"
            :maxlength="selector.max_query_length ?? 256"
            value-key="value"
            label-key="label"
            icon="i-lucide-search"
            placeholder="Search available options…"
            class="w-full"
        >
            <template #item="{ item }">
                <div class="min-w-0 flex-1">
                    <p class="truncate text-sm font-medium">
                        {{ item.label }}
                    </p>

                    <p
                        v-if="item.description"
                        class="line-clamp-2 text-xs text-muted"
                    >
                        {{ item.description }}
                    </p>
                </div>
            </template>

            <template #empty>
                <div class="px-3 py-4 text-center text-sm text-muted">
                    <template v-if="!queryReady">
                        Enter at least {{ minimumQueryLength }}
                        characters.
                    </template>

                    <template v-else-if="loading"> Searching… </template>

                    <template v-else-if="error"> Search unavailable. </template>

                    <template v-else> No matching options. </template>
                </div>
            </template>
        </UInputMenu>

        <div
            v-if="error"
            role="alert"
            class="flex items-center justify-between gap-2"
        >
            <p class="text-xs text-error">
                {{ error }}
            </p>

            <UButton
                type="button"
                size="xs"
                color="neutral"
                variant="outline"
                label="Retry"
                :disabled="disabled || loading"
                @click="retrySearch"
            />
        </div>

        <p v-if="truncated" class="text-xs text-muted">
            <template v-if="remoteSearch">
                More results may be available. Refine your search.
            </template>

            <template v-else>
                Only the returned options are searchable.
            </template>
        </p>
    </div>
</template>
