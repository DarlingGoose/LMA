<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import type { DashboardWidget } from '~/composables/useWidgetDashboard'

type TileSize = DashboardWidget['size']
type Tile = { id: string; label: string; size: TileSize; height?: DashboardWidget['height'] }
const props = withDefaults(defineProps<{ tiles: Tile[]; busy?: boolean; narrow?: boolean; resetGeneration?: number }>(), { busy: false, narrow: false, resetGeneration: 0 })
const emit = defineEmits<{ reorder: [ids: string[]]; resize: [id: string, size: TileSize, height: 0 | 1 | 2] }>()

const sizes: TileSize[] = ['compact', 'normal', 'wide']
const arranging = ref(false)
const order = ref<string[]>([])
const preview = reactive<Record<string, { size: TileSize; height: 0 | 1 | 2 }>>({})
const dragging = ref('')
const liveMessage = ref('')
let gesture: { id: string; kind: 'move' | 'resize'; pointer: number; x: number; y: number; active: boolean; original: string[]; size: TileSize; height: 0 | 1 | 2; timer?: ReturnType<typeof setTimeout> } | null = null

watch(() => props.tiles.map(tile => tile.id), ids => {
  if (gesture?.active) return
  order.value = ids
}, { immediate: true })
watch(() => props.resetGeneration, () => {
  order.value = props.tiles.map(tile => tile.id)
  for (const id of Object.keys(preview)) delete preview[id]
  liveMessage.value = 'Layout save failed. Previous arrangement restored.'
})
watch(() => props.tiles.map(tile => `${tile.id}:${tile.size}:${tile.height || 0}`), () => {
  for (const tile of props.tiles) {
    const current = preview[tile.id]
    if (current && current.size === tile.size && current.height === (tile.height || 0)) delete preview[tile.id]
  }
})

const orderedTiles = computed(() => {
  const byId = new Map(props.tiles.map(tile => [tile.id, tile]))
  return [...order.value.map(id => byId.get(id)).filter((tile): tile is Tile => !!tile), ...props.tiles.filter(tile => !order.value.includes(tile.id))]
})
function geometry(tile: Tile) { return preview[tile.id] || { size: tile.size, height: tile.height || 0 } }
function tileClass(tile: Tile) {
  const { size, height } = geometry(tile)
  return ['col-span-1', props.narrow ? '' : size === 'wide' ? 'min-[640px]:col-span-6' : size === 'normal' ? 'min-[640px]:col-span-3' : 'min-[640px]:col-span-2', height === 2 ? 'min-h-[30rem]' : height === 1 ? 'min-h-[20rem]' : '']
}
function move(ids: string[], id: string, to: number) {
  const current = ids.indexOf(id)
  if (current < 0 || to < 0 || to >= ids.length || current === to) return ids
  const result = [...ids]
  result.splice(current, 1)
  result.splice(to, 0, id)
  return result
}
function keyboardMove(id: string, direction: number) {
  if (props.busy) return
  const next = move(order.value, id, order.value.indexOf(id) + direction)
  if (next === order.value) return
  order.value = next
  emit('reorder', next)
  liveMessage.value = `Moved ${props.tiles.find(tile => tile.id === id)?.label || 'widget'} to position ${next.indexOf(id) + 1}`
}
function chooseSize(tile: Tile, size: TileSize, height: 0 | 1 | 2) {
  if (props.busy) return
  preview[tile.id] = { size, height }
  emit('resize', tile.id, size, height)
  liveMessage.value = `Resized ${tile.label}`
}
function begin(event: PointerEvent, tile: Tile, kind: 'move' | 'resize') {
  if (!arranging.value || props.busy || event.button !== 0) return
  const handle = event.currentTarget as HTMLElement
  const current = geometry(tile)
  gesture = { id: tile.id, kind, pointer: event.pointerId, x: event.clientX, y: event.clientY, active: event.pointerType !== 'touch', original: [...order.value], size: current.size, height: current.height }
  if (event.pointerType === 'touch') {
    gesture.timer = setTimeout(() => {
      if (gesture?.id === tile.id && gesture.pointer === event.pointerId) {
        gesture.active = true
        dragging.value = tile.id
        handle.setPointerCapture(event.pointerId)
      }
    }, 350)
  } else {
    dragging.value = tile.id
    handle.setPointerCapture(event.pointerId)
  }
}
function progress(event: PointerEvent) {
  const state = gesture
  if (!state || state.pointer !== event.pointerId) return
  if (!state.active) {
    if (Math.hypot(event.clientX - state.x, event.clientY - state.y) > 8) { clearTimeout(state.timer); gesture = null }
    return
  }
  event.preventDefault()
  if (state.kind === 'move') {
    const target = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>('[data-layout-tile-id]')?.dataset.layoutTileId
    if (target && target !== state.id) order.value = move(order.value, state.id, order.value.indexOf(target))
  } else {
    const sizeIndex = Math.max(0, Math.min(2, sizes.indexOf(state.size) + Math.round((event.clientX - state.x) / 120)))
    const height = Math.max(0, Math.min(2, state.height + Math.round((event.clientY - state.y) / 140))) as 0 | 1 | 2
    preview[state.id] = { size: sizes[sizeIndex]!, height }
  }
}
function finish(event: PointerEvent, cancelled = false) {
  const state = gesture
  if (!state || state.pointer !== event.pointerId) return
  clearTimeout(state.timer)
  gesture = null
  dragging.value = ''
  if (!state.active || cancelled) {
    order.value = state.original
    delete preview[state.id]
    return
  }
  if (state.kind === 'move') {
    if (order.value.join('\0') !== state.original.join('\0')) emit('reorder', [...order.value])
  } else {
    const current = preview[state.id]
    if (current && (current.size !== state.size || current.height !== state.height)) emit('resize', state.id, current.size, current.height)
    else delete preview[state.id]
  }
}
function escape(event: KeyboardEvent) {
  if (event.key !== 'Escape') return
  if (gesture) {
    clearTimeout(gesture.timer)
    order.value = gesture.original
    delete preview[gesture.id]
    gesture = null
    dragging.value = ''
  } else arranging.value = false
}
onBeforeUnmount(() => clearTimeout(gesture?.timer))
</script>

<template>
  <div class="space-y-2" @keydown="escape">
    <div v-if="tiles.length" class="flex justify-end">
      <button type="button" class="rounded-md border border-default px-2.5 py-1 text-xs font-medium hover:bg-elevated" :aria-pressed="arranging" @click="arranging = !arranging">{{ arranging ? 'Done arranging' : 'Arrange widgets' }}</button>
    </div>
    <p class="sr-only" aria-live="polite">{{ liveMessage }}</p>
    <div class="grid grid-cols-1 gap-4 min-[640px]:grid-cols-6" :class="narrow ? 'widget-tiles-narrow' : ''">
      <section v-for="(tile, index) in orderedTiles" :key="tile.id" :data-layout-tile-id="tile.id" class="relative min-w-0 space-y-2 rounded-xl" :class="[...tileClass(tile), dragging === tile.id ? 'ring-2 ring-primary' : '']" :aria-label="tile.label">
        <div v-if="arranging" class="flex items-center gap-1 rounded-lg border border-default bg-elevated p-1">
          <button type="button" class="widget-tile-handle cursor-grab rounded px-2 py-1 text-xs hover:bg-default" :aria-label="`Drag ${tile.label}`" @pointerdown="begin($event, tile, 'move')" @pointermove="progress" @pointerup="finish" @pointercancel="finish($event, true)">⠿</button>
          <span class="min-w-0 flex-1 truncate text-xs font-medium">{{ tile.label }}</span>
          <button type="button" class="rounded px-1 text-xs disabled:opacity-40" :disabled="busy || index === 0" :aria-label="`Move ${tile.label} earlier`" @click="keyboardMove(tile.id, -1)">←</button>
          <button type="button" class="rounded px-1 text-xs disabled:opacity-40" :disabled="busy || index === orderedTiles.length - 1" :aria-label="`Move ${tile.label} later`" @click="keyboardMove(tile.id, 1)">→</button>
          <select :value="geometry(tile).size" :disabled="busy || narrow" :aria-label="`Width of ${tile.label}`" class="rounded border border-default bg-default p-1 text-xs" @change="chooseSize(tile, ($event.target as HTMLSelectElement).value as TileSize, geometry(tile).height)"><option v-for="size in sizes" :key="size" :value="size">{{ size }}</option></select>
          <select :value="geometry(tile).height" :disabled="busy" :aria-label="`Height of ${tile.label}`" class="rounded border border-default bg-default p-1 text-xs" @change="chooseSize(tile, geometry(tile).size, Number(($event.target as HTMLSelectElement).value) as 0 | 1 | 2)"><option :value="0">Auto</option><option :value="1">Medium</option><option :value="2">Tall</option></select>
          <button type="button" class="widget-tile-handle cursor-nwse-resize rounded px-2 py-1 text-xs hover:bg-default" :aria-label="`Drag to resize ${tile.label}`" @pointerdown="begin($event, tile, 'resize')" @pointermove="progress" @pointerup="finish" @pointercancel="finish($event, true)">◢</button>
        </div>
        <slot :tile="tile" :index="index" />
      </section>
    </div>
  </div>
</template>

<style scoped>
.widget-tile-handle { touch-action: none; }
@media (min-width: 640px) {
  .widget-tiles-narrow { grid-template-columns: minmax(0, 1fr); }
}
</style>
