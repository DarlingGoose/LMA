
<script setup lang="ts">
import { computed } from 'vue'
import type {
    WidgetLifecycle,
} from '~/utils/widgetLifecycle'

const props = defineProps<{
    state: WidgetLifecycle
    failedCount?: number
    refreshing?: boolean
}>()

const emit = defineEmits<{
    retry: []
}>()

const presentation = computed(() => {
    switch (props.state) {
        case 'loading':
            return {
                icon: 'i-lucide-loader-circle',
                title: 'Loading data…',
                description: '',
                tone: 'neutral',
                retry: false,
            }

        case 'refreshing':
            return {
                icon: 'i-lucide-refresh-cw',
                title: 'Refreshing data…',
                description: '',
                tone: 'neutral',
                retry: false,
            }

        case 'partial':
            return {
                icon: 'i-lucide-triangle-alert',
                title: 'Some data is unavailable',
                description: 'Available results are still displayed.',
                tone: 'warning',
                retry: true,
            }

        case 'stale':
            return {
                icon: 'i-lucide-clock',
                title: 'Showing last known data',
                description: 'The latest update could not be retrieved.',
                tone: 'warning',
                retry: true,
            }

        case 'permission_denied':
            return {
                icon: 'i-lucide-lock-keyhole',
                title: 'Access unavailable',
                description: 'Check your account connection and permissions.',
                tone: 'error',
                retry: true,
            }

        case 'error':
            return {
                icon: 'i-lucide-circle-alert',
                title: 'Unable to load data',
                description: 'The data source could not be reached.',
                tone: 'error',
                retry: true,
            }

        case 'snapshot':
            return {
                icon: 'i-lucide-archive',
                title: 'Saved snapshot',
                description: '',
                tone: 'neutral',
                retry: false,
            }

        default:
            return null
    }
})

const blocking = computed(() =>
    ['error', 'permission_denied'].includes(props.state),
)
</script>

<template>
    <div
        v-if="presentation"
        :role="blocking ? 'alert' : 'status'"
        :class="
            blocking
                ? 'flex flex-col items-center gap-2 py-6 text-center'
                : 'flex min-w-0 items-center gap-2 rounded-lg bg-elevated/50 px-3 py-2'
        "
    >
        <UIcon
            :name="presentation.icon"
            class="shrink-0"
            :class="[
                blocking ? 'size-7' : 'size-4',
                presentation.tone === 'error'
                    ? 'text-error'
                    : presentation.tone === 'warning'
                      ? 'text-warning'
                      : 'text-muted',
                ['loading', 'refreshing'].includes(state)
                    ? 'motion-safe:animate-spin'
                    : '',
            ]"
        />

        <div class="min-w-0 flex-1">
            <p
                class="font-medium"
                :class="blocking ? 'text-sm' : 'text-xs'"
            >
                {{ presentation.title }}
            </p>

            <p
                v-if="presentation.description"
                class="mt-0.5 text-xs text-muted"
            >
                {{ presentation.description }}
            </p>
        </div>

        <UButton
            v-if="presentation.retry"
            color="neutral"
            variant="outline"
            size="xs"
            :loading="refreshing"
            @click="emit('retry')"
        >
            Retry
        </UButton>
    </div>
</template>

