import player from '../../../configs/plugins/packages/cider/1.0.0/player.html?raw'

const frame = document.createElement('iframe')
frame.title = 'Cider player custom view'
frame.setAttribute('sandbox', 'allow-scripts')
document.querySelector('#app')?.append(frame)
window.addEventListener('message', event => {
  if (event.source === frame.contentWindow && event.data === 'package-pass') document.body.dataset.packageResult = 'pass'
  if (event.source === frame.contentWindow && event.data === 'package-fail') document.body.dataset.packageResult = 'fail'
})
const mock = `<script>
window.LMAWidget = {
  version: 1,
  subscribe: (id, listener) => { listener({status:'ready',data:id==='current'?{info:{name:'Fixture song',artistName:'Fixture artist',durationInMillis:180000,currentPlaybackTime:20}}:{is_playing:true}}); return ()=>{}; },
  getSnapshot: async () => ({info:{name:'Fixture song'}}),
  invoke: async id => { window.lastAction=id; document.body.dataset.lastAction=id; },
  setPreferredSize: async () => 250
};
<\/script>`
const check = `<script>
(async () => {
  const buttons=[...document.querySelectorAll('button')];
  const labels=buttons.every(button => button.getAttribute('aria-label'));
  const status=document.querySelector('[role="status"]');
  const focusable=buttons[0].tabIndex>=0;
  buttons[0].click();
  await Promise.resolve();
  parent.postMessage(labels && focusable && status && window.lastAction==='previous' && document.querySelector('#title')?.textContent==='Fixture song' ? 'package-pass':'package-fail','*');
})();
<\/script>`
frame.srcdoc = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'"></head><body>${mock}${player}${check}</body></html>`
