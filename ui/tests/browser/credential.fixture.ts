import { createApp, h, nextTick, ref } from 'vue'
import CredentialFields from '../../app/components/CredentialFields.vue'
import type { CredentialSetupField } from '../../app/types/api'

const fields: CredentialSetupField[] = [
  { name: 'key', label: 'Credential key', type: 'text', required: true },
  { name: 'kind', label: 'Credential type', type: 'select', required: true, options: ['api_key', 'basic'] },
  { name: 'username', label: 'Username', type: 'text', when: 'basic', required: true },
  { name: 'secret', label: 'Secret', type: 'password', required: true, write_only: true },
]
const form = ref<Record<string, string>>({ kind: 'api_key' })
const app = createApp({ render: () => h(CredentialFields, { fields, modelValue: form.value, 'onUpdate:modelValue': value => { form.value = value } }) })
app.mount('#app')

const result = document.querySelector('#result')!
try {
  const kind = document.querySelector<HTMLSelectElement>('#credential-kind')!
  const secret = document.querySelector<HTMLInputElement>('#credential-secret')!
  const username = document.querySelector<HTMLInputElement>('#credential-username')!
  if (!kind || !secret || !username) throw new Error('schema fields missing')
  if (secret.type !== 'password' || !secret.required) throw new Error('secret is not a required password input')
  if (username.required || username.offsetParent !== null) throw new Error('basic username shown for API key')
  for (const field of fields) {
    const input = document.getElementById(`credential-${field.name}`)
    const label = document.querySelector<HTMLLabelElement>(`label[for="credential-${field.name}"]`)
    if (!input || !label) throw new Error(`missing accessible label for ${field.name}`)
  }
  kind.value = 'basic'
  kind.dispatchEvent(new Event('change', { bubbles: true }))
  await nextTick()
  if (!username.required || username.offsetParent === null) throw new Error('basic username did not appear')
  username.value = 'account'
  username.dispatchEvent(new Event('input', { bubbles: true }))
  await nextTick()
  if (form.value.username !== 'account') throw new Error('form model did not update')
  result.setAttribute('data-result', 'pass')
} catch (error) {
  result.setAttribute('data-result', 'fail')
  result.textContent = String(error)
}
