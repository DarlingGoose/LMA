<script setup lang="ts">
import type { WidgetContext } from "~/types/widgets";
import WidgetImage from "./WidgetImage.vue";

defineProps<{
    resourceId: string;
    itemId: string;
    alt: string;
    context: WidgetContext;
    reader?: boolean;
    zoom?: number;
}>();
</script>

<template>
    <WidgetImage
        :resource-id="resourceId"
        :value="itemId"
        :alt="alt"
        :context="context"
        :reader="reader"
        :zoom="zoom"
        size="full"
        aspect-ratio="auto"
        object-fit="contain"
    />
</template>
