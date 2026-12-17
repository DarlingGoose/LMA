<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";

import type { WidgetContext, WidgetNode } from "~/types/widgets";

import { safeWidgetImageUrl } from "~/types/widgets";
import { acquireWidgetImage } from "~/utils/widgetImageResources";

const props = defineProps<{
    value?: unknown;
    resourceId?: string;
    alt?: string;
    context: WidgetContext;
    size?: WidgetNode["image_size"];
    aspectRatio?: WidgetNode["aspect_ratio"];
    objectFit?: WidgetNode["object_fit"];
    fallbackIcon?: WidgetNode["fallback_icon"];
    reader?: boolean;
    zoom?: number;
    decorative?: boolean;
}>();

const root = ref<HTMLElement | null>(null);
const imageUrl = ref("");
const status = ref<"idle" | "loading" | "ready" | "error">("idle");
const errorDetail = ref("");

const mounted = ref(false);
const nearViewport = ref(false);

let observer: IntersectionObserver | undefined;
let generation = 0;
let releaseLease: (() => void) | undefined;

const allowedMimeTypes = new Set([
    "image/png",
    "image/jpeg",
    "image/webp",
    "image/gif",
]);

const icons = {
    image: "i-lucide-image",
    book: "i-lucide-book-open",
    video: "i-lucide-video",
    music: "i-lucide-music",
    file: "i-lucide-file",
    user: "i-lucide-user",
    "image-off": "i-lucide-image-off",
};

const icon = computed(() => icons[props.fallbackIcon || "image"]);

const sizeClass = computed(() => {
    if (props.reader) return "w-full min-h-32";

    switch (props.size) {
        case "small":
            return "w-16 shrink-0";
        case "medium":
            return "w-28 shrink-0";
        case "large":
            return "w-40 shrink-0";
        case "full":
            return "w-full";
        default:
            return "max-w-full";
    }
});

const ratio = computed(() => {
    if (props.reader) return undefined;

    if (props.aspectRatio === "auto") return undefined;

    if (props.aspectRatio) {
        return props.aspectRatio.replace(":", " / ");
    }

    if (
        props.size === "small" ||
        props.size === "medium" ||
        props.size === "large"
    ) {
        return "1 / 1";
    }

    return undefined;
});

const fit = computed(() => {
    if (props.reader) return "contain";

    return (
        props.objectFit ||
        (props.size && props.size !== "full" ? "cover" : "contain")
    );
});

const itemId = computed(() =>
    typeof props.value === "string" || typeof props.value === "number"
        ? String(props.value)
        : undefined,
);

function release() {
    releaseLease?.();
    releaseLease = undefined;
    imageUrl.value = "";
}

function cancel() {
    generation++;
    releaseLease?.();
    releaseLease = undefined;
}

function reset() {
    cancel();
    release();
    errorDetail.value = "";
    status.value = "idle";
}

async function load() {
    if (!mounted.value || !nearViewport.value) return;

    cancel();
    release();

    const current = generation;
    status.value = "loading";
    errorDetail.value = "";

    try {
        if (!props.resourceId) {
            const url = safeWidgetImageUrl(props.value, window.location.origin);

            if (!url) throw new Error("Image unavailable");

            imageUrl.value = url;
            return;
        }

        const loader = props.context.resourceLoader;
        const resourceId = props.resourceId;
        const requestedItem = itemId.value;

        if (!loader) throw new Error("Image unavailable");

        const identity = JSON.stringify([
            props.context.resourceIdentity,
            resourceId,
            requestedItem ?? null,
        ]);
        const lease = acquireWidgetImage(identity, signal =>
            loader(resourceId, requestedItem, signal),
        );
        releaseLease = lease.release;
        const resource = await lease.promise;

        if (current !== generation) {
            return;
        }

        if (!allowedMimeTypes.has(resource.mime)) {
            throw new Error("Invalid image type");
        }

        imageUrl.value = resource.url;
    } catch (error) {
        if (current === generation) {
            release();
            errorDetail.value = error instanceof Error ? error.message : "Image unavailable";
            status.value = "error";
        }
    }
}

function imageLoaded(event: Event) {
    const image = event.target as HTMLImageElement;

    if (image.getAttribute("src") === imageUrl.value) {
        status.value = "ready";
    }
}

function imageFailed(event: Event) {
    const image = event.target as HTMLImageElement;

    if (image.getAttribute("src") !== imageUrl.value) return;

    release();
    status.value = "error";
}

watch(
    [
        () => props.resourceId,
        itemId,
        () => props.context.resourceIdentity,
        () => props.context.resourceLoader,
    ],
    () => {
        reset();

        if (nearViewport.value) void load();
    },
);

onMounted(() => {
    mounted.value = true;

    if (!root.value || typeof IntersectionObserver === "undefined") {
        nearViewport.value = true;
        void load();
        return;
    }

    observer = new IntersectionObserver(
        ([entry]) => {
            if (!entry) return;

            nearViewport.value = entry.isIntersecting;

            if (entry.isIntersecting) {
                if (status.value === "idle") void load();
            } else if (status.value === "loading") {
                reset();
            }
        },
        {
            rootMargin: "150px",
            threshold: 0,
        },
    );

    observer.observe(root.value);
});

onUnmounted(() => {
    mounted.value = false;
    observer?.disconnect();
    reset();
});
</script>

<template>
    <div
        ref="root"
        class="relative flex items-center rounded-lg bg-elevated"
        :class="[
            sizeClass,
            reader ? 'overflow-auto' : 'overflow-hidden',
            !ratio && status !== 'ready' ? 'min-h-16' : '',
            reader ? 'justify-start' : 'justify-center',
        ]"
        :style="{ aspectRatio: ratio }"
        :aria-busy="status === 'loading'"
    >
        <img
            v-if="imageUrl"
            :key="imageUrl"
            :src="imageUrl"
            :alt="decorative ? '' : alt || 'Widget image'"
            decoding="async"
            referrerpolicy="no-referrer"
            class="block"
            :class="[
                status !== 'ready' ? 'opacity-0' : '',
                reader
                    ? 'h-auto shrink-0'
                    : ratio
                      ? 'absolute inset-0 h-full w-full'
                      : 'h-auto max-h-64 max-w-full',
            ]"
            :style="
                reader
                    ? {
                          width: `${zoom || 100}%`,
                          maxWidth: 'none',
                          objectFit: fit,
                      }
                    : { objectFit: fit }
            "
            @load="imageLoaded"
            @error="imageFailed"
        />

        <div
            v-if="status !== 'ready'"
            class="flex flex-col items-center justify-center gap-1 p-2 text-muted"
            :class="ratio ? 'absolute inset-0' : ''"
        >
            <UIcon
                :name="status === 'loading' ? 'i-lucide-loader-circle' : icon"
                class="size-6"
                :class="status === 'loading' ? 'motion-safe:animate-spin' : ''"
                aria-hidden="true"
            />

            <button
                v-if="status === 'error' && !decorative"
                type="button"
                class="rounded px-2 py-1 text-xs hover:bg-accented focus-visible:outline-primary"
                :aria-label="`Retry ${alt || 'image'}`"
                :title="errorDetail"
                @click.stop="load"
            >
                Retry
            </button>

            <span v-else class="sr-only" role="status">
                {{ status === "loading" ? "Loading image" : "Image pending" }}
            </span>
        </div>
    </div>
</template>
