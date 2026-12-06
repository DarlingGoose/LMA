<script setup lang="ts">
export interface FolderTreeItem {
  name: string
  path: string
}

defineOptions({
  name: 'FileTreeNode',
})

const props = withDefaults(defineProps<{
  connectorId: string
  path: string
  label: string
  depth?: number
  isRoot?: boolean
  online?: boolean
  activeConnectorId: string
  activePath: string
  expandedMap: Record<string, boolean>
  childrenMap: Record<string, FolderTreeItem[]>
  loadingMap: Record<string, boolean>
}>(), {
  depth: 0,
  isRoot: false,
  online: true,
})

const emit = defineEmits<{
  select: [connectorId: string, path: string]
  toggle: [connectorId: string, path: string]
}>()

const nodeKey = computed(() => `${props.connectorId}::${props.path}`)
const isExpanded = computed(() => Boolean(props.expandedMap[nodeKey.value]))
const isLoading = computed(() => Boolean(props.loadingMap[nodeKey.value]))
const isActive = computed(
  () => props.connectorId === props.activeConnectorId && props.path === props.activePath,
)
const hasLoaded = computed(() => Object.prototype.hasOwnProperty.call(props.childrenMap, nodeKey.value))
const childFolders = computed(() => props.childrenMap[nodeKey.value] ?? [])

function handleToggle(ev: Event) {
  ev.stopPropagation()
  emit('toggle', props.connectorId, props.path)
}

function handleSelect() {
  emit('select', props.connectorId, props.path)
}
</script>

<template>
  <div>
    <div
      class="group flex items-center gap-1 rounded-md py-1 pr-2 text-xs transition-colors select-none cursor-pointer"
      :class="isActive ? 'bg-primary/12 text-primary font-medium' : 'text-default hover:bg-muted/60'"
      :style="{ paddingLeft: `${depth * 14 + 6}px` }"
      @click="handleSelect"
    >
      <button
        type="button"
        class="size-5 shrink-0 inline-flex items-center justify-center rounded hover:bg-muted text-muted hover:text-highlighted"
        :aria-label="isExpanded ? `Collapse ${label}` : `Expand ${label}`"
        @click="handleToggle"
      >
        <UIcon
          v-if="isLoading"
          name="i-lucide-loader-2"
          class="size-3.5 animate-spin"
        />
        <UIcon
          v-else
          name="i-lucide-chevron-right"
          class="size-3.5 transition-transform duration-150"
          :class="{ 'rotate-90': isExpanded }"
        />
      </button>

      <span v-if="isRoot" class="relative shrink-0 inline-flex items-center">
        <UIcon name="i-lucide-hard-drive" class="size-3.5" :class="isActive ? 'text-primary' : 'text-muted'" />
        <span
          class="absolute -bottom-0.5 -right-0.5 size-1.5 rounded-full ring-1 ring-default"
          :class="online ? 'bg-success' : 'bg-muted'"
        />
      </span>
      <UIcon
        v-else
        :name="isExpanded || isActive ? 'i-lucide-folder-open' : 'i-lucide-folder'"
        class="size-3.5 shrink-0"
        :class="isActive ? 'text-primary' : 'text-primary/80'"
      />

      <span class="truncate flex-1" :title="label">
        {{ label }}
      </span>
    </div>

    <div v-if="isExpanded">
      <FileTreeNode
        v-for="child in childFolders"
        :key="`${connectorId}::${child.path}`"
        :connector-id="connectorId"
        :path="child.path"
        :label="child.name"
        :depth="depth + 1"
        :active-connector-id="activeConnectorId"
        :active-path="activePath"
        :expanded-map="expandedMap"
        :children-map="childrenMap"
        :loading-map="loadingMap"
        @select="(cid, p) => emit('select', cid, p)"
        @toggle="(cid, p) => emit('toggle', cid, p)"
      />
      <div
        v-if="hasLoaded && !isLoading && childFolders.length === 0"
        class="py-1 text-[11px] italic text-muted/80 select-none"
        :style="{ paddingLeft: `${(depth + 1) * 14 + 28}px` }"
      >
        No subfolders
      </div>
    </div>
  </div>
</template>
