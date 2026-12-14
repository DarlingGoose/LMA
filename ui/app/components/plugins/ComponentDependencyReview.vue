<script setup lang="ts">
import { computed } from 'vue'
interface Entry {
  kind: string
  id: string
  version: string
  origin: string
  trust: string
  permissions?: string[]
  requires?: string[]
  required_by?: string[]
}
const props = defineProps<{
  title: string
  lock: { root: string; sha256: string; entries: Entry[] }
  changed?: string[]
  newPermissions?: string[]
}>()
const rootEntry = computed(() => props.lock.entries.find(entry => entry.kind === 'plugin' && entry.id === props.lock.root))
function scope(entry: Entry): string {
  if (entry.kind === 'plugin' && entry.id === props.lock.root) return 'root'
  const key = `${entry.kind}:${entry.id}${entry.kind === 'component' ? `@${entry.version}` : ''}`
  return rootEntry.value?.requires?.includes(key) ? 'direct' : 'transitive'
}
</script>

<template>
  <section class="rounded border border-default bg-elevated p-2 text-xs space-y-1" :aria-label="title">
    <h4 class="font-medium">{{ title }}</h4>
    <ul class="space-y-1">
      <li v-for="entry in lock.entries" :key="`${entry.kind}:${entry.id}:${entry.version}`">
        <span class="font-medium">{{ entry.id }}@{{ entry.version }}</span>
        <span> · {{ scope(entry) }} · {{ entry.origin }} · {{ entry.trust }}</span>
        <span v-if="entry.permissions?.length"> · permissions: {{ entry.permissions.join(', ') }}</span>
        <span v-if="entry.required_by?.length"> · required by {{ entry.required_by.join(', ') }}</span>
      </li>
    </ul>
    <p v-if="changed?.length">Changed: {{ changed.join(', ') }}</p>
    <p v-if="newPermissions?.length">New permissions: {{ newPermissions.join(', ') }}</p>
    <p class="text-muted break-all">Lock {{ lock.sha256 }}</p>
  </section>
</template>
