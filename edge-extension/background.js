import {createController} from './controller.js';
const controller = createController(chrome);

chrome.runtime.onMessage.addListener((message, sender, reply) => {
  if (!controller.acceptsSender(sender)) return false;
  if (!message || message.type !== 'router-action' || typeof message.action !== 'string') return false;
  controller.perform(message.action, {
    confirmed: message.confirmed === true,
    enabled: message.enabled
  }).then(reply, err => reply({version: 1, ok: false, message: err.message}));
  return true;
});

chrome.commands.onCommand.addListener(command => {
  const actions = {'capture-command': 'capture', 'copy-result': 'copy', 'open-router': 'open'};
  const action = actions[command];
  if (!action) return;
  controller.perform(action).catch(async err => {
    const [tab] = await chrome.tabs.query({active: true, lastFocusedWindow: true});
    if (!tab) return;
    await chrome.action.setBadgeText({tabId: tab.id, text: '!'});
    await chrome.action.setTitle({tabId: tab.id, title: `Clipboard Router — ${err.message}`});
  });
});
let timer;
function returned() {
  clearTimeout(timer);
  timer = setTimeout(() => {
    // Expected refusals (external clipboard changes, another foreground app,
    // unknown tab) are silent in automatic mode; explicit actions show the reason.
    controller.automatic().catch(() => {});
  }, 250);
}
chrome.tabs.onActivated.addListener(returned);
chrome.tabs.onUpdated.addListener((_id, change) => {if (change.url || change.status === 'complete') returned();});
chrome.windows.onFocusChanged.addListener(returned);
chrome.permissions.onRemoved.addListener(async permissions => {
  if (permissions.permissions?.includes('tabs')) await chrome.storage.local.set({auto: false});
});
