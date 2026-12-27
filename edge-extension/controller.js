import {route, sameContext, digest} from './route.js';

export const HOST = 'com.nobodyworld.clipboard_router';
const ACTIONS = new Set(['check', 'capture', 'copy', 'confirm', 'rebind', 'open', 'auto']);

// No page script/content script may call this surface. The popup and named
// keyboard commands are the only explicit entry points. No shell text is sent.
export function createController(api, clock = () => Date.now(), uuid = () => crypto.randomUUID()) {
  let identityPromise;
  let queue = Promise.resolve();
  const serialize = fn => {
    const next = queue.then(fn, fn);
    queue = next.catch(() => {});
    return next;
  };
  async function identity() {
    if (!identityPromise) identityPromise = (async () => {
      const local = await api.storage.local.get('profile');
      const session = await api.storage.session.get('session');
      const profile = local.profile || uuid();
      const instance = session.session || uuid();
      if (!local.profile) await api.storage.local.set({profile});
      if (!session.session) await api.storage.session.set({session: instance});
      return {profile, session: instance};
    })().catch(e => {identityPromise = undefined; throw e;});
    return identityPromise;
  }
  async function context() {
    const [tab] = await api.tabs.query({active: true, lastFocusedWindow: true});
    if (!tab || !Number.isSafeInteger(tab.id) || tab.id < 0 || tab.incognito) {
      throw new Error('Use a normal Edge tab. InPrivate capture is disabled.');
    }
    const window = await api.windows.get(tab.windowId);
    if (!window.focused) throw new Error('Return to the foreground Edge window and try again.');
    if (!tab.url) throw new Error('Click this extension in the current tab to grant one-tab access.');
    await route(tab.url);
    const ids = await identity();
    return {...ids, tab: tab.id, url: tab.url, title: (tab.title || '').slice(0, 160), incognito: false};
  }
  async function native(action, c, fields = {}) {
    if (!ACTIONS.has(action)) throw new Error('Unsupported action. This extension cannot run commands.');
    let response;
    try {
      response = await api.runtime.sendNativeMessage(HOST, {
        version: 1, action, context: c, nonce: uuid(), sentAt: clock(), ...fields
      });
    } catch {
      throw new Error('Desktop connection unavailable. Start ClipboardRouter.exe, then register this extension ID in Settings / Edge setup.');
    }
    if (!response || response.version !== 1 || typeof response.ok !== 'boolean') {
      throw new Error('Invalid native response. No delivery was assumed.');
    }
    if (!response.ok) throw new Error(response.message || 'The native app refused the operation.');
    return response;
  }
  async function key(c) {return digest(c.profile + '\0' + (await route(c.url)).canonical);}
  async function binding(c) {return `${await key(c)}:${c.session}:${c.tab}`;}
  async function remember(c) {
    const {tracked = []} = await api.storage.local.get('tracked');
    const k = await key(c);
    await api.storage.local.set({tracked: [k, ...tracked.filter(x => x !== k)].slice(0, 64)});
  }
  async function decorate(r, c) {
    const data = await api.storage.session.get('copies');
    const copy = data.copies?.[await binding(c)];
    const eligible = Boolean(copy && copy.jobId === r.jobId && copy.copyId === r.copyId);
    return {...r, displayUrl: (await route(c.url)).display, pageTitle: c.title, canConfirm: eligible};
  }
  async function badge(r, tabId) {
    const label = r.delivery === 'USER_CONFIRMED' ? 'SENT' : r.available ? 'READY' : r.jobId ? 'WAIT' : '';
    await api.action.setBadgeText({tabId, text: label});
    await api.action.setTitle({tabId, title: `Clipboard Router — ${r.message}`});
  }
  async function operate(action, options = {}) {
    if (!ACTIONS.has(action)) throw new Error('Unsupported action; no command execution API exists.');
    const c = await context();
    let r;
    if (action === 'auto') {
      if (options.confirmed !== true || typeof options.enabled !== 'boolean') throw new Error('Explicit auto-load consent is required.');
      if (options.enabled && !await api.permissions.contains({permissions: ['tabs']})) {
        throw new Error('Automatic return detection requires the optional tabs permission.');
      }
      r = await native('auto', c, {confirmed: true, enabled: options.enabled});
      await api.storage.local.set({auto: options.enabled});
      return decorate(r, c);
    }
    if (action === 'rebind') {
      if (options.confirmed !== true) throw new Error('Explicit rebind confirmation is required.');
      r = await native('rebind', c, {confirmed: true});
      const {copies = {}} = await api.storage.session.get('copies');
      delete copies[await binding(c)];
      await api.storage.session.set({copies});
    } else if (action === 'copy' || action === 'confirm') {
      const current = await native('check', c);
      if (action === 'confirm') {
        if (options.confirmed !== true) throw new Error('Confirm only after you pasted AND sent the result.');
        const checked = await decorate(current, c);
        if (!checked.canConfirm) throw new Error('No matching recent copy receipt in this tab. Copy its result first.');
      }
      const now = await context();
      if (!await sameContext(c, now)) throw new Error('Tab or conversation changed. Nothing was copied or confirmed.');
      r = await native(action, now, {
        jobId: current.jobId || '', copyId: current.copyId || '',
        confirmed: action === 'confirm', auto: options.automatic === true
      });
      // Clipboard writes cannot be made atomic with arbitrary browser navigation.
      // Report the race honestly and never insert text or submit anything ourselves.
      const after = await context();
      if (!await sameContext(now, after)) {
        const {copies = {}} = await api.storage.session.get('copies');
        delete copies[await binding(c)];
        await api.storage.session.set({copies});
        throw new Error('The page changed during the operation. The clipboard may have changed; verify the destination before pasting. Delivery is not confirmed.');
      }
      if (action === 'copy' && r.copyId && r.delivery === 'COPIED') {
        const {copies = {}} = await api.storage.session.get('copies');
        copies[await binding(c)] = {jobId: r.jobId, copyId: r.copyId, at: clock()};
        const retained = Object.fromEntries(Object.entries(copies).sort((a,b) => b[1].at-a[1].at).slice(0,64));
        await api.storage.session.set({copies: retained});
      }
    } else {
      r = await native(action, c);
    }
    if (action === 'capture' || action === 'rebind') await remember(c);
    await badge(r, c.tab);
    return decorate(r, c);
  }
  async function automatic() {
    const {auto = false, tracked = []} = await api.storage.local.get(['auto', 'tracked']);
    if (!auto || !await api.permissions.contains({permissions: ['tabs']})) return;
    const c = await context();
    if (!tracked.includes(await key(c))) return; // no passive recording of other browsing
    return operate('copy', {automatic: true});
  }
  return {
    perform: (action, options) => serialize(() => operate(action, options)),
    automatic: () => serialize(automatic),
    context,
    acceptsSender(sender) {
      return sender?.id === api.runtime.id && !sender.tab && sender.url === api.runtime.getURL('popup.html');
    }
  };
}
