import { createApp, h } from 'vue'
import ComposedChatUI from '../../app/components/ComposedChatUI.vue'

const app = createApp({
  render: () => h(ComposedChatUI, {
    block: {
      id: 'composition-1', title: 'Watch next', components: [
        { type: 'text', text: '<script>window.bad = true</script> Resume here' },
        { type: 'metric', label: 'Remaining', value: '11 min' },
        { type: 'widget', widget: { instance_id: 'video-1', connector_id: 'device', plugin_id: 'library', widget_id: 'video', revision: 4, mode: 'live', label: 'Video' } },
      ],
    },
  }),
})
app.component('WidgetsWidgetInstance', {
  props: ['block'],
  render() { return h('div', { 'data-widget-instance': '' }, (this as { block: { instance_id: string } }).block.instance_id) },
})
app.mount('#app')
document.documentElement.dataset.result = !('bad' in window) && document.querySelector('[data-widget-instance]')?.textContent === 'video-1' && document.querySelector('section')?.textContent?.includes('11 min') ? 'pass' : 'fail'
