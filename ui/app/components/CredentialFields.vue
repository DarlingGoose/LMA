<script setup lang="ts">
import type { CredentialSetupField } from '~/types/api'

const props = withDefaults(defineProps<{
  fields: CredentialSetupField[]
  modelValue: Record<string, string>
  idPrefix?: string
}>(), { idPrefix: 'credential' })
const emit = defineEmits<{ 'update:modelValue': [value: Record<string, string>] }>()

function setValue(name: string, value: string) {
  emit('update:modelValue', { ...props.modelValue, [name]: value })
}

function onInput(name: string, event: Event) {
  setValue(name, (event.target as HTMLInputElement).value)
}
</script>

<template>
  <div class="grid gap-3 sm:grid-cols-2">
    <div v-for="field in fields" v-show="!field.when || field.when === modelValue.kind" :key="field.name" class="space-y-1">
      <label :for="`${idPrefix}-${field.name}`" class="block text-xs font-medium text-highlighted">
        {{ field.label }}<span v-if="field.required" aria-hidden="true"> *</span>
      </label>
      <select
        v-if="field.type === 'select'"
        :id="`${idPrefix}-${field.name}`"
        :name="field.name"
        :value="modelValue[field.name] || ''"
        :required="field.required"
        class="w-full rounded-md border border-muted bg-default px-3 py-2 text-sm text-highlighted"
        @change="onInput(field.name, $event)"
      >
        <option v-for="option in field.options || []" :key="option" :value="option">{{ option }}</option>
      </select>
      <input
        v-else
        :id="`${idPrefix}-${field.name}`"
        :name="field.name"
        :value="modelValue[field.name] || ''"
        :type="field.type"
        :required="field.required && (!field.when || field.when === modelValue.kind)"
        autocomplete="off"
        class="w-full rounded-md border border-muted bg-default px-3 py-2 text-sm text-highlighted"
        @input="onInput(field.name, $event)"
      >
    </div>
  </div>
</template>
