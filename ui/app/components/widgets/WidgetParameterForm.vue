<script setup lang="ts">
import { computed, reactive, ref, watch } from "vue";
import type { WidgetDefinition } from "~/types/widgets";
import type {
    WidgetParameterSelector,
    WidgetSelectorResponse,
} from "~/types/widgets";
import {
    widgetParameterDefaults,
    widgetParameterErrors,
} from "~/utils/widgetParameters";

const props = defineProps<{
    parameters: WidgetDefinition["parameters"];
    values?: Record<string, unknown>;
    busy?: boolean;
    selectors?: Record<string, WidgetParameterSelector>;

    loadOptions?: (
        parameterId: string,
        query: string,
        signal: AbortSignal,
    ) => Promise<WidgetSelectorResponse>;
}>();

const emit = defineEmits<{
    submit: [values: Record<string, unknown>];
    cancel: [];
}>();

const draft = reactive<Record<string, unknown>>({});
const submitted = ref(false);

const entries = computed(() => Object.entries(props.parameters ?? {}));

const errors = computed(() => widgetParameterErrors(props.parameters, draft));

watch(
    () => [props.parameters, props.values],
    () => {
        for (const key of Object.keys(draft)) {
            delete draft[key];
        }

        Object.assign(
            draft,
            widgetParameterDefaults(props.parameters),
            props.values ?? {},
        );

        submitted.value = false;
    },
    { immediate: true, deep: true },
);

function fieldLabel(name: string): string {
    return name
        .replace(/[_-]/g, " ")
        .replace(/^./, (character) => character.toUpperCase());
}

function updateValue(name: string, raw: string) {
    const spec = props.parameters?.[name];

    if (!spec) return;

    if (raw === "") {
        delete draft[name];
        return;
    }

    switch (spec.type.trim().toLowerCase()) {
        case "integer":
        case "number":
            draft[name] = Number(raw);
            break;

        case "boolean":
            draft[name] = raw === "true";
            break;

        default:
            draft[name] = raw;
    }
}

function submit() {
    submitted.value = true;

    if (Object.keys(errors.value).length) return;

    emit("submit", { ...draft });
}
</script>

<template>
    <form class="min-w-0 space-y-4" novalidate @submit.prevent="submit">
        <div class="flex flex-col items-center gap-2 py-3 text-center">
            <div class="rounded-xl bg-elevated p-3">
                <UIcon name="i-lucide-settings-2" class="size-6 text-muted" />
            </div>

            <h3 class="text-sm font-semibold text-highlighted">
                Configure widget
            </h3>

            <p class="max-w-xs text-xs text-muted">
                Provide the information needed to load this widget.
            </p>
        </div>

        <UFormField
            v-for="[name, spec] in entries"
            :key="name"
            :label="selectors?.[name]?.label || fieldLabel(name)"
            :required="spec.required"
            :description="spec.description"
            :error="submitted ? errors[name] : undefined"
        >
            <WidgetsWidgetParameterSelector
                v-if="selectors?.[name] && loadOptions"
                :model-value="String(draft[name] ?? '')"
                :selector="selectors![name]!"
                :disabled="busy"
                :load-options="
                    (query, signal) => loadOptions!(name, query, signal)
                "
                @update:model-value="(value) => updateValue(name, value)"
            />
            <!-- Enumerated options -->
            <USelect
                v-else-if="spec.enum?.length"
                :model-value="
                    draft[name] === undefined ? undefined : String(draft[name])
                "
                :items="spec.enum"
                :placeholder="`Select ${fieldLabel(name).toLowerCase()}`"
                :disabled="busy"
                class="w-full"
                @update:model-value="
                    (value) => updateValue(name, String(value ?? ''))
                "
            />

            <!-- Boolean, including an unset value -->
            <USelect
                v-else-if="spec.type.toLowerCase() === 'boolean'"
                :model-value="
                    draft[name] === undefined ? undefined : String(draft[name])
                "
                :items="[
                    { label: 'Yes', value: 'true' },
                    { label: 'No', value: 'false' },
                ]"
                placeholder="Select an option"
                :disabled="busy"
                class="w-full"
                @update:model-value="
                    (value) => updateValue(name, String(value ?? ''))
                "
            />

            <!-- Numeric input -->
            <UInput
                v-else-if="
                    ['integer', 'number'].includes(spec.type.toLowerCase())
                "
                :model-value="
                    draft[name] === undefined ? '' : String(draft[name])
                "
                type="number"
                :min="spec.minimum"
                :max="spec.maximum"
                :step="spec.type.toLowerCase() === 'integer' ? 1 : 'any'"
                :disabled="busy"
                class="w-full"
                @update:model-value="
                    (value) => updateValue(name, String(value ?? ''))
                "
            />

            <!-- String input -->
            <UInput
                v-else
                :model-value="String(draft[name] ?? '')"
                :maxlength="spec.max_length || undefined"
                :placeholder="`Enter ${fieldLabel(name).toLowerCase()}`"
                :disabled="busy"
                class="w-full"
                @update:model-value="
                    (value) => updateValue(name, String(value ?? ''))
                "
            />
        </UFormField>

        <UButton
            type="submit"
            block
            color="primary"
            :loading="busy"
            icon="i-lucide-arrow-right"
        >
            Load widget
        </UButton>
    </form>
</template>
