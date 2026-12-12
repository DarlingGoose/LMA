<script setup lang="ts">
const props = defineProps<{
  modelValue: string[]
  label: string
  placeholder: string
  emptyMessage: string
}>()

const emit = defineEmits<{
  'update:modelValue': [value: string[]]
}>()

const newItem = ref('')

function normalize(value: string): string[] {
  return value.split(/[,\n]+/).map(item => item.trim()).filter(Boolean)
}

function addItems() {
  const additions = normalize(newItem.value)
  if (!additions.length) return
  emit('update:modelValue', [...new Set([...props.modelValue, ...additions])])
  newItem.value = ''
}

function updateItem(index: number, value: string) {
  const next = [...props.modelValue]
  next[index] = value
  emit('update:modelValue', next)
}

function removeItem(index: number) {
  emit('update:modelValue', props.modelValue.filter((_, itemIndex) => itemIndex !== index))
}
</script>

<template>
  <div class="space-y-2">
    <p class="text-sm font-medium text-default">{{ label }}</p>
    <p v-if="modelValue.length === 0" class="text-sm text-muted">{{ emptyMessage }}</p>
    <div v-for="(item, index) in modelValue" :key="index" class="flex items-center gap-2">
      <UInput
        :model-value="item"
        :aria-label="`${label} ${index + 1}`"
        class="min-w-0 flex-1"
        @update:model-value="updateItem(index, String($event))"
      />
      <UButton
        color="error"
        variant="ghost"
        icon="i-lucide-x"
        :aria-label="`Remove ${item || `${label} ${index + 1}`}`"
        @click="removeItem(index)"
      />
    </div>
    <div class="flex items-center gap-2">
      <UInput
        v-model="newItem"
        :placeholder="placeholder"
        :aria-label="`Add ${label}`"
        class="min-w-0 flex-1"
        @keydown.enter.prevent="addItems"
      />
      <UButton variant="outline" icon="i-lucide-plus" :disabled="!newItem.trim()" @click="addItems">Add</UButton>
    </div>
    <p class="text-xs text-muted">Add one at a time, or paste several separated by commas or lines.</p>
  </div>
</template>
