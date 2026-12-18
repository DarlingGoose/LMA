import { createApp, defineComponent, h, onMounted, ref } from 'vue'
import WidgetTileGrid from '../../app/components/widgets/WidgetTileGrid.vue'

type Size = 'compact' | 'normal' | 'wide'
type Tile = { id: string; label: string; size: Size; height: 0 | 1 | 2 }
const tiles = ref<Tile[]>([
  { id: 'alpha', label: 'Alpha', size: 'normal', height: 0 },
  { id: 'beta', label: 'Beta', size: 'normal', height: 0 },
])
const mounts: Record<string, number> = {}
const resetGeneration = ref(0)
const Child = defineComponent({
  props: { id: { type: String, required: true } },
  setup(props) {
    onMounted(() => { mounts[props.id] = (mounts[props.id] || 0) + 1 })
    return () => h('div', { 'data-child': props.id }, `${props.id} mounts=${mounts[props.id] || 0}`)
  },
})
const fixture = { tiles, mounts, resetGeneration, rejectNext: false }
Object.assign(window, { tileFixture: fixture })
const events: string[] = []
for (const type of ['pointerdown', 'pointermove', 'pointerup', 'pointercancel']) document.addEventListener(type, event => { events.push(`${type}:${(event as PointerEvent).pointerType}:${(event.target as HTMLElement).getAttribute('aria-label') || ''}`) })
Object.assign(window, { tileEvents: events })
createApp({
  render: () => h(WidgetTileGrid, {
    tiles: tiles.value,
    resetGeneration: resetGeneration.value,
    onReorder: (ids: string[]) => { if (fixture.rejectNext) { fixture.rejectNext = false; return }; const byId = new Map(tiles.value.map(tile => [tile.id, tile])); tiles.value = ids.map(id => byId.get(id)!) },
    onResize: (id: string, size: Size, height: 0 | 1 | 2) => { tiles.value = tiles.value.map(tile => tile.id === id ? { ...tile, size, height } : tile) },
  }, { default: ({ tile }: { tile: Tile }) => h(Child, { id: tile.id }) }),
}).mount('#app')
