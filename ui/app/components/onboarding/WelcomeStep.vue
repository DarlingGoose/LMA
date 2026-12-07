<script setup lang="ts">
import { FEATURE_PILLARS } from '~/data/features'
</script>

<template>
  <div class="space-y-6">
    <div class="space-y-2">
      <p class="text-xs font-semibold uppercase tracking-wider text-primary">Step 1 of 7</p>
      <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted focus:outline-none" tabindex="-1">
        Welcome to Local Model Anywhere
      </h1>
      <p class="text-sm text-muted leading-relaxed max-w-2xl">
        This short guide introduces how LMA connects your local hardware, workspaces, storage, reliability checks, and optional tools. Everything here is optional — you can skip any step, defer device setup, or return from your account menu anytime.
      </p>
    </div>

    <div class="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
      <div
        v-for="pillar in FEATURE_PILLARS"
        :key="pillar.id"
        class="rounded-xl border border-muted bg-elevated/60 p-4 flex items-start gap-3"
      >
        <div class="p-2 rounded-lg bg-default border border-muted text-primary shrink-0">
          <UIcon :name="pillar.icon" class="size-4" />
        </div>
        <div class="space-y-1 min-w-0">
          <h2 class="text-sm font-semibold text-highlighted">{{ pillar.title }}</h2>
          <p class="text-xs text-muted leading-relaxed">{{ pillar.tagline }}</p>
        </div>
      </div>
    </div>

    <div class="rounded-xl border border-muted bg-default p-4 space-y-2.5 text-xs">
      <h2 class="text-sm font-semibold text-highlighted flex items-center gap-1.5">
        <UIcon name="i-lucide-info" class="size-4 text-primary" />
        Hosted gateway vs. self-hosted server
      </h2>
      <p class="text-muted leading-relaxed">
        Whether you are using a hosted LMA gateway or your own self-hosted server, model inference runs on your connected Ollama hardware over outbound authenticated tunnels. Control-plane traffic and hosted project storage traverse the gateway unless you configure a local private data store.
      </p>
      <p class="text-muted leading-relaxed">
        No device is required right now to finish this guide, organize workspaces, or explore settings.
      </p>
    </div>
  </div>
</template>
