import test from 'node:test';
import assert from 'node:assert/strict';
import {readFileSync, readdirSync} from 'node:fs';
const manifest=JSON.parse(readFileSync(new URL('../edge-extension/manifest.json',import.meta.url),'utf8'));
test('extension uses minimal explicit capabilities and no passive content script',()=>{
 assert.equal(manifest.manifest_version,3);
 assert.deepEqual(manifest.permissions.toSorted(),['activeTab','nativeMessaging','storage'].toSorted());
 assert.deepEqual(manifest.optional_permissions,['tabs']);
 for(const key of ['content_scripts','host_permissions','externally_connectable','web_accessible_resources'])assert.equal(manifest[key],undefined);
 assert.equal(manifest.background.type,'module');
 assert.deepEqual(Object.keys(manifest.commands).toSorted(),['capture-command','copy-result','open-router'].toSorted());
});
test('UI code uses no HTML injection, external fetch, eval or remote assets',()=>{
 for(const filename of readdirSync(new URL('../edge-extension/',import.meta.url)).filter(x=>/\.(js|html|css)$/.test(x))){
  const text=readFileSync(new URL('../edge-extension/'+filename,import.meta.url),'utf8');
  for(const bad of ['innerHTML','insertAdjacentHTML','eval(','new Function(','fetch(','XMLHttpRequest','https://fonts.']) assert.equal(text.includes(bad),false,filename+' includes '+bad);
 }
});
test('dependency graph is deliberately empty, not a fabricated private package',()=>{
 const pkg=JSON.parse(readFileSync(new URL('../package.json',import.meta.url),'utf8'));
 const lock=JSON.parse(readFileSync(new URL('../package-lock.json',import.meta.url),'utf8'));
 assert.deepEqual(pkg.dependencies,{});assert.deepEqual(pkg.devDependencies,{});assert.deepEqual(Object.keys(lock.packages),['']);
});
