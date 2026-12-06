<script setup lang="ts">
interface XmlTreeNode {
  id: string
  kind: 'element' | 'text' | 'comment' | 'cdata'
  tag?: string
  attrs?: Array<{ name: string; value: string }>
  text?: string
  children?: XmlTreeNode[]
}

const props = withDefaults(defineProps<{
  code: string
  title?: string
  streaming?: boolean
}>(), {
  title: '',
  streaming: false,
})

const mode = ref<'tree' | 'code'>('tree')
const copied = ref(false)
const collapsed = reactive<Record<string, boolean>>({})

const parsed = computed<{ root: XmlTreeNode | null; error: string; rootTag: string }>(() => {
  const src = (props.code || '').trim()
  if (!src || props.streaming || !import.meta.client) {
    return { root: null, error: '', rootTag: '' }
  }
  try {
    const parser = new DOMParser()
    const doc = parser.parseFromString(src, 'application/xml')
    const parseErr = doc.querySelector('parsererror')
    if (parseErr) {
      return { root: null, error: 'Invalid XML (showing raw code)', rootTag: '' }
    }
    const rootEl = doc.documentElement
    if (!rootEl) {
      return { root: null, error: 'Empty XML document', rootTag: '' }
    }

    let counter = 0
    const walk = (node: Node, depth: number): XmlTreeNode | null => {
      if (node.nodeType === Node.ELEMENT_NODE) {
        const el = node as Element
        const id = `n-${counter++}`
        const attrs = Array.from(el.attributes).map(a => ({ name: a.name, value: a.value }))
        const children: XmlTreeNode[] = []
        for (const child of Array.from(el.childNodes)) {
          const built = walk(child, depth + 1)
          if (built) children.push(built)
        }
        // Collapse deeper branches by default so large XML files stay readable.
        if (depth >= 2 && children.length > 0 && collapsed[id] === undefined) {
          collapsed[id] = true
        }
        return { id, kind: 'element', tag: el.tagName, attrs, children }
      }
      if (node.nodeType === Node.TEXT_NODE) {
        const val = (node.nodeValue || '').trim()
        if (!val) return null
        return { id: `t-${counter++}`, kind: 'text', text: val }
      }
      if (node.nodeType === Node.CDATA_SECTION_NODE) {
        const val = node.nodeValue || ''
        return { id: `cd-${counter++}`, kind: 'cdata', text: val }
      }
      if (node.nodeType === Node.COMMENT_NODE) {
        const val = (node.nodeValue || '').trim()
        if (!val) return null
        return { id: `cm-${counter++}`, kind: 'comment', text: val }
      }
      return null
    }

    const root = walk(rootEl, 0)
    return { root, error: '', rootTag: rootEl.tagName }
  } catch {
    return { root: null, error: 'Could not parse XML', rootTag: '' }
  }
})

const effectiveMode = computed<'tree' | 'code'>(() => {
  if (props.streaming || !parsed.value.root) return 'code'
  return mode.value
})

interface FlatRow {
  id: string
  depth: number
  kind: 'element' | 'text' | 'comment' | 'cdata'
  tag?: string
  attrs?: Array<{ name: string; value: string }>
  inlineText?: string
  text?: string
  hasChildren: boolean
  childCount: number
  isCollapsed: boolean
}

const flatRows = computed<FlatRow[]>(() => {
  const root = parsed.value.root
  if (!root) return []
  const rows: FlatRow[] = []
  const visit = (node: XmlTreeNode, depth: number) => {
    if (node.kind === 'element') {
      const kids = node.children || []
      const singleText = kids.length === 1 && kids[0]?.kind === 'text' ? kids[0].text : undefined
      const hasComplexChildren = singleText === undefined && kids.length > 0
      const isCollapsed = !!collapsed[node.id]
      rows.push({
        id: node.id,
        depth,
        kind: 'element',
        tag: node.tag,
        attrs: node.attrs,
        inlineText: singleText,
        hasChildren: hasComplexChildren,
        childCount: kids.length,
        isCollapsed,
      })
      if (hasComplexChildren && !isCollapsed) {
        for (const c of kids) visit(c, depth + 1)
      }
    } else {
      rows.push({
        id: node.id,
        depth,
        kind: node.kind,
        text: node.text,
        hasChildren: false,
        childCount: 0,
        isCollapsed: false,
      })
    }
  }
  visit(root, 0)
  return rows
})

function toggleNode(id: string) {
  collapsed[id] = !collapsed[id]
}

async function copyCode() {
  try {
    await navigator.clipboard.writeText(props.code)
    copied.value = true
    setTimeout(() => {
      copied.value = false
    }, 1500)
  } catch {
    // ignore
  }
}
</script>

<template>
  <div class="rounded-xl border border-muted bg-default overflow-hidden text-xs">
    <div class="flex flex-wrap items-center justify-between gap-2 border-b border-muted bg-elevated/70 px-3 py-1.5">
      <div class="flex items-center gap-2 min-w-0">
        <UBadge color="info" variant="subtle" size="xs" class="uppercase font-mono">
          XML
        </UBadge>
        <span class="font-medium text-highlighted truncate">
          {{ title || (parsed.rootTag ? `<${parsed.rootTag}>` : 'XML Document') }}
        </span>
        <span v-if="parsed.error" class="text-[11px] text-warning truncate">
          {{ parsed.error }}
        </span>
      </div>

      <div class="flex items-center gap-1 shrink-0">
        <UButton
          v-if="parsed.root"
          size="xs"
          :color="effectiveMode === 'tree' ? 'primary' : 'neutral'"
          :variant="effectiveMode === 'tree' ? 'soft' : 'ghost'"
          icon="i-lucide-list-tree"
          label="Tree"
          @click="mode = 'tree'"
        />
        <UButton
          size="xs"
          :color="effectiveMode === 'code' ? 'primary' : 'neutral'"
          :variant="effectiveMode === 'code' ? 'soft' : 'ghost'"
          icon="i-lucide-code"
          label="Code"
          @click="mode = 'code'"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="ghost"
          :icon="copied ? 'i-lucide-check' : 'i-lucide-copy'"
          :label="copied ? 'Copied' : 'Copy'"
          @click="copyCode"
        />
      </div>
    </div>

    <!-- Collapsible XML Tree -->
    <div
      v-if="effectiveMode === 'tree'"
      class="p-3 overflow-x-auto max-h-80 overflow-y-auto font-mono text-[11px] leading-relaxed space-y-0.5 bg-default"
    >
      <div
        v-for="row in flatRows"
        :key="row.id"
        class="flex items-start gap-1 whitespace-pre-wrap break-all"
        :style="{ paddingLeft: `${row.depth * 14}px` }"
      >
        <template v-if="row.kind === 'element'">
          <button
            v-if="row.hasChildren"
            type="button"
            class="mt-0.5 text-muted hover:text-highlighted shrink-0"
            :aria-label="row.isCollapsed ? 'Expand element' : 'Collapse element'"
            @click="toggleNode(row.id)"
          >
            <UIcon
              :name="row.isCollapsed ? 'i-lucide-chevron-right' : 'i-lucide-chevron-down'"
              class="size-3"
            />
          </button>
          <span v-else class="w-3 shrink-0" />

          <span>
            <span class="text-primary font-medium">&lt;{{ row.tag }}</span><template
              v-for="attr in row.attrs"
              :key="attr.name"
            > <span class="text-warning">{{ attr.name }}</span>=<span class="text-success">"{{ attr.value }}"</span></template><span
              class="text-primary font-medium"
            >{{ !row.hasChildren && row.inlineText === undefined ? ' /&gt;' : '&gt;' }}</span><template
              v-if="row.inlineText !== undefined"
            ><span class="text-default">{{ row.inlineText }}</span><span class="text-primary font-medium">&lt;/{{ row.tag }}&gt;</span></template><template
              v-else-if="row.hasChildren && row.isCollapsed"
            ><span class="text-muted"> … ({{ row.childCount }}) </span><span class="text-primary font-medium">&lt;/{{ row.tag }}&gt;</span></template>
          </span>
        </template>

        <template v-else-if="row.kind === 'comment'">
          <span class="w-3 shrink-0" />
          <span class="text-muted italic">&lt;!-- {{ row.text }} --&gt;</span>
        </template>

        <template v-else-if="row.kind === 'cdata'">
          <span class="w-3 shrink-0" />
          <span class="text-muted">&lt;![CDATA[{{ row.text }}]]&gt;</span>
        </template>

        <template v-else>
          <span class="w-3 shrink-0" />
          <span class="text-default">{{ row.text }}</span>
        </template>
      </div>
    </div>

    <!-- Raw XML Code -->
    <pre
      v-else
      class="p-3 overflow-x-auto max-h-80 overflow-y-auto font-mono text-[11px] text-default bg-default"
    ><code>{{ code }}</code></pre>
  </div>
</template>
