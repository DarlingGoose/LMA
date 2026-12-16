<script setup lang="ts">
import { ref, useId } from "vue";
withDefaults(
    defineProps<{
        title: string;
        description?: string;
        size?: "compact" | "normal" | "wide";
        refreshing?: boolean;
        refreshable?: boolean;
        hostActionsOnly?: boolean;
    }>(),
    {
        size: "normal",
        refreshing: false,
        refreshable: true,
        hostActionsOnly: false,
    },
);

defineEmits<{
    refresh: [];
}>();

const diagnosticsOpen = ref(false);
const diagnosticsId = useId();
</script>

<template>
    <section
        class="min-w-0 w-full"
        :class="[
            hostActionsOnly ? '' : 'lma-panel rounded-xl',
            size === 'compact'
                ? 'max-w-sm p-3'
                : size === 'wide'
                  ? 'w-full p-4'
                  : 'max-w-2xl p-4',
        ]"
        :aria-label="hostActionsOnly ? `${title} actions` : title"
    >
        <!-- Shared header -->
        <header
            v-if="!hostActionsOnly"
            class="mb-3 flex min-w-0 items-center gap-2"
        >
            <div class="min-w-0 flex-1">
                <h2
                    class="truncate text-sm font-semibold text-highlighted"
                    :title="title"
                >
                    {{ title }}
                </h2>
            </div>

            <UButton
                v-if="refreshable"
                icon="i-lucide-refresh-cw"
                color="neutral"
                variant="ghost"
                size="sm"
                class="shrink-0"
                :loading="refreshing"
                aria-label="Refresh widget"
                title="Refresh widget"
                @click="$emit('refresh')"
            />

            <UButton
                v-if="$slots.diagnostics || description"
                icon="i-lucide-ellipsis"
                color="neutral"
                variant="ghost"
                size="sm"
                class="shrink-0"
                aria-label="Widget information and diagnostics"
                title="Widget information and diagnostics"
                :aria-expanded="diagnosticsOpen"
                :aria-controls="diagnosticsId"
                @click="diagnosticsOpen = !diagnosticsOpen"
            />
        </header>

        <!-- Plugin-defined content -->
        <div class="min-w-0 space-y-3">
            <slot />
        </div>

        <!-- Footer -->
        <div v-if="$slots.footer && !hostActionsOnly" class="mt-3">
            <slot name="footer" />
        </div>

        <!-- Technical information -->
        <div
            v-if="!hostActionsOnly"
            v-show="diagnosticsOpen"
            :id="diagnosticsId"
            class="mt-3 space-y-3 border-t border-default pt-3"
        >
            <p v-if="description" class="text-xs leading-relaxed text-muted">
                {{ description }}
            </p>

            <slot name="diagnostics" />
        </div>
    </section>
</template>
