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

const selectorKey = computed(() => JSON.stringify(props.selector));

const normalizedQuery = computed(() => query.value.trim());

const requestKey = computed(() =>
    JSON.stringify([selectorKey.value, normalizedQuery.value]),
);
const minimumQueryLength = computed(() => props.selector.min_query_length ?? 0);

const debounce = computed(() => props.selector.debounce_ms ?? 300);

const queryReady = computed(
    () => Array.from(query.value.trim()).length >= minimumQueryLength.value,
);

const items = computed(() => {
    const result = [...options.value];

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
    set: (value: string | undefined) => {
        selectedOption.value = items.value.find((item) => item.value === value);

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

async function search(force = false) {
    if (!opened.value || props.disabled || !queryReady.value) {
        return;
    }

    const key = requestKey.value;

    if (!force && (requestedKey === key || completedKey === key)) {
        return;
    }

    cancelSearch();

    const currentGeneration = generation;
    const currentController = new AbortController();
    const currentQuery = normalizedQuery.value;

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
            currentGeneration !== generation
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
    } catch {
        if (
            currentController.signal.aborted ||
            currentGeneration !== generation
        ) {
            return;
        }

        error.value = "Unable to load available options.";
        options.value = [];
        truncated.value = false;

        // Do not repeatedly retry the same failed query.
        completedKey = key;
    } finally {
        if (currentGeneration === generation) {
            loading.value = false;
            controller = undefined;
            requestedKey = undefined;
        }
    }
}

function scheduleSearch(immediate = false) {
    if (!opened.value || props.disabled || !queryReady.value) {
        cancelSearch();
        return;
    }

    const key = requestKey.value;

    if (requestedKey === key || completedKey === key) {
        return;
    }

    cancelSearch();

    requestedKey = key;
    loading.value = true;
    error.value = "";

    if (immediate) {
        requestedKey = undefined;
        void search();
        return;
    }

    timer = setTimeout(() => {
        timer = undefined;
        requestedKey = undefined;
        void search();
    }, debounce.value);
}

function retrySearch() {
    cancelSearch();
    completedKey = undefined;
    opened.value = true;
    scheduleSearch(true);
}

watch(
    [opened, normalizedQuery, selectorKey, () => props.disabled],
    (
        [isOpen, currentQuery, currentSelector, disabled],
        [wasOpen, previousQuery, previousSelector, wasDisabled],
    ) => {
        if (currentSelector !== previousSelector) {
            cancelSearch();
            completedKey = undefined;
            options.value = [];
            truncated.value = false;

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

        if (!wasOpen || wasDisabled || currentSelector !== previousSelector) {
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
            More results may be available. Refine your search.
        </p>
    </div>
</template>
