const el = id => document.getElementById(id);
let current;
let busy = false;
function controls() {
  for (const id of ['capture', 'copy', 'open', 'refresh', 'rebind', 'auto']) el(id).disabled = busy;
  el('copy').disabled = busy || !current?.available;
  el('confirm').disabled = busy || !current?.canConfirm || !el('attest').checked;
}
function render(r) {
  current = r;
  el('status').textContent = r.delivery === 'USER_CONFIRMED' ? 'Marked sent' : r.available ? 'Result ready' : r.jobId ? 'Not ready' : 'Connected';
  el('job').textContent = r.jobId ? `JOB ${r.jobId.slice(0, 8)}` : 'NO JOB';
  el('page-title').textContent = r.pageTitle || r.title || 'Current Edge tab';
  el('url').textContent = r.displayUrl || 'Use a saved conversation URL.';
  el('message').textContent = r.message;
  el('auto').checked = r.autoClipboard === true;
  el('error').hidden = true;
  controls();
}
async function action(name, fields = {}) {
  busy = true; controls();
  el('error').hidden = true;
  try {
    const r = await chrome.runtime.sendMessage({type: 'router-action', action: name, ...fields});
    if (!r?.ok) throw new Error(r?.message || 'No response. Start the desktop application and check its Edge registration.');
    render(r);
    if (name === 'capture' || name === 'copy' || name === 'rebind') el('attest').checked = false;
  } catch (err) {
    el('error').textContent = err.message;
    el('error').hidden = false;
    if (name === 'check') {current = undefined; el('status').textContent = 'Action needed'; el('message').textContent = 'No current job is assumed. Check the tab or desktop connection below.';}
  } finally {busy = false; controls();}
}
el('capture').addEventListener('click', () => action('capture'));
el('copy').addEventListener('click', () => action('copy'));
el('open').addEventListener('click', () => action('open'));
el('refresh').addEventListener('click', () => action('check'));
el('attest').addEventListener('change', controls);
el('confirm').addEventListener('click', () => action('confirm', {confirmed: true}));
el('rebind').addEventListener('click', () => {
  if (window.confirm('Bind the newest job for this conversation/profile to this tab? Other duplicate tabs will be refused until deliberately rebound.')) action('rebind', {confirmed: true});
});
el('auto').addEventListener('change', async event => {
  const enabled = event.target.checked;
  if (enabled) {
    // Permission request must remain directly inside this explicit user gesture.
    const granted = await chrome.permissions.request({permissions: ['tabs']});
    if (!granted) {event.target.checked = false; return;}
  }
  await action('auto', {enabled, confirmed: true});
});
el('extension-id').textContent = `Extension ID: ${chrome.runtime.id}`;
action('check');
