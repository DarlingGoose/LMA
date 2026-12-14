import { createApp, h, nextTick } from 'vue'
import ComponentDependencyReview from '../../app/components/plugins/ComponentDependencyReview.vue'

const lock = { root: 'app', sha256: 'a'.repeat(64), entries: [
  { kind: 'plugin', id: 'app', version: '1.0.0', origin: 'store:app', trust: 'community', permissions: ['runtime:host-command'], requires: ['plugin:library'] },
  { kind: 'plugin', id: 'library', version: '1.0.0', origin: 'store:library', trust: 'verified', permissions: ['tool:read:read'], requires: ['component:library/card@1.0.0'], required_by: ['plugin:app'] },
  { kind: 'component', id: 'library/card', version: '1.0.0', origin: 'store:library', trust: 'verified', permissions: ['snapshot'], required_by: ['plugin:library'] },
] }
createApp({ render: () => h(ComponentDependencyReview, { title: 'Component dependency install preview', lock, changed: ['plugin:library@1.0.0'], newPermissions: ['library:tool:read:read'] }) }).mount('#app')
void nextTick(() => {
  const text = document.querySelector('#app')?.textContent ?? ''
  document.body.dataset.componentResult = text.includes('library@1.0.0 · direct') && text.includes('library/card@1.0.0 · transitive') && text.includes('New permissions: library:tool:read:read') && text.includes(lock.sha256) ? 'pass' : 'fail'
})
