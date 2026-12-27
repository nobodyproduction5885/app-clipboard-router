import test from 'node:test';
import assert from 'node:assert/strict';
import {createController, HOST} from '../edge-extension/controller.js';
import {digest, route} from '../edge-extension/route.js';

function storage() {
 const data = {};
 return {data,async get(keys){if(typeof keys==='string')return {[keys]:data[keys]};return Object.fromEntries(keys.map(k=>[k,data[k]]));},async set(values){Object.assign(data,structuredClone(values));},async remove(key){delete data[key];}};
}
function fixture() {
 let sequence = 0;
 const calls = [];
 const state = {tab:{id:1,windowId:9,url:'https://chatgpt.com/c/abcdefgh',title:'Conversation A',incognito:false},focused:true,tabs:false,reply:null,query:null};
 const api = {
  storage:{local:storage(),session:storage()},
  tabs:{async query(){return state.query ? state.query() : [structuredClone(state.tab)];}},
  windows:{async get(){return {focused:state.focused};}},
  permissions:{async contains(){return state.tabs;}},
  action:{async setBadgeText(){},async setTitle(){}},
  runtime:{id:'a'.repeat(32),getURL:path=>`chrome-extension://${'a'.repeat(32)}/${path}`,
   async sendNativeMessage(host,request){assert.equal(host,HOST);calls.push(structuredClone(request));return state.reply ? state.reply(request) : {version:1,ok:true,message:'NOT READY',jobId:'job-a',execution:'CAPTURED',delivery:'NOT_COPIED',available:false};}
  }
 };
 const controller=createController(api,()=>123456,()=>`id-${++sequence}`);
 return {api,state,calls,controller};
}
const ready=(r,job='job-a',copy='copy-a')=>({version:1,ok:true,message:'Ready',jobId:job,copyId:copy,execution:'COMPLETED',delivery:r.action==='confirm'?'USER_CONFIRMED':'COPIED',available:true});

test('explicit capture sends trusted context, no clipboard or command text',async()=>{
 const f=fixture();const r=await f.controller.perform('capture');
 assert.ok(r.ok);assert.equal(f.calls.length,1);
 const q=f.calls[0];assert.equal(q.action,'capture');assert.equal(q.context.tab,1);assert.equal(q.context.url,f.state.tab.url);
 assert.equal(q.version,1);assert.equal(q.sentAt,123456);assert.equal(q.origin,undefined);assert.equal(q.command,undefined);
 assert.equal(f.api.storage.local.data.tracked.length,1);assert.ok(!JSON.stringify(f.api.storage.local.data).includes('chatgpt.com'));
});
test('identity initialization is stable across worker controllers',async()=>{
 const f=fixture();const a=await f.controller.context();
 const second=createController(f.api,()=>1,()=> 'new-unused-id');const b=await second.context();
 assert.equal(a.profile,b.profile);assert.equal(a.session,b.session);
});
test('new browser session gets a new binding',async()=>{
 const f=fixture();const a=await f.controller.context();delete f.api.storage.session.data.session;
 const b=await createController(f.api,()=>1,()=> 'new-session').context();
 assert.equal(a.profile,b.profile);assert.notEqual(a.session,b.session);
});
for(const [name,modify] of [
 ['InPrivate',f=>f.state.tab.incognito=true],['missing URL',f=>delete f.state.tab.url],
 ['unfocused window',f=>f.state.focused=false],['missing tab',f=>f.state.query=()=>[]],
 ['new-chat URL',f=>f.state.tab.url='https://chatgpt.com/'],
]) test(`${name} cannot capture`,async()=>{const f=fixture();modify(f);await assert.rejects(f.controller.perform('capture'));assert.equal(f.calls.length,0);});
for(const action of ['run','eval','shell','register','saveSettings','attach-output']) test(`no native ${action} API`,async()=>{
 const f=fixture();await assert.rejects(f.controller.perform(action));assert.equal(f.calls.length,0);
});
test('untrusted content scripts, websites and other extension pages cannot invoke popup channel',()=>{
 const f=fixture();const sender={id:f.api.runtime.id,url:f.api.runtime.getURL('popup.html')};
 assert.equal(f.controller.acceptsSender(sender),true);
 for(const bad of [{...sender,tab:{id:1}},{...sender,id:'other'},{...sender,url:'https://chatgpt.com/'},{...sender,url:f.api.runtime.getURL('unknown.html')},null]) assert.equal(f.controller.acceptsSender(bad),false);
});
test('copy checks latest identity twice, then records a copy not a website delivery',async()=>{
 const f=fixture();f.state.reply=r=>ready(r);
 const r=await f.controller.perform('copy');
 assert.deepEqual(f.calls.map(x=>x.action),['check','copy']);assert.equal(f.calls[1].jobId,'job-a');
 assert.equal(r.canConfirm,true);assert.equal(r.delivery,'COPIED');
 assert.equal(f.api.storage.session.data.copies[Object.keys(f.api.storage.session.data.copies)[0]].copyId,'copy-a');
});
test('tab changes between check and copy are refused before the write',async()=>{
 const f=fixture();f.state.reply=r=>{if(r.action==='check')f.state.tab.id=2;return ready(r);};
 await assert.rejects(f.controller.perform('copy'),/Tab or conversation changed/);
 assert.deepEqual(f.calls.map(x=>x.action),['check']);
});
test('tab changes after copy are disclosed as uncertain, never marked sent',async()=>{
 const f=fixture();f.state.reply=r=>{if(r.action==='copy')f.state.tab.id=2;return ready(r);};
 await assert.rejects(f.controller.perform('copy'),/clipboard may have changed/);
 assert.deepEqual(f.calls.map(x=>x.action),['check','copy']);assert.deepEqual(f.api.storage.session.data.copies,{});
});
test('confirmation requires the explicit sent attestation and matching copy',async()=>{
 const f=fixture();f.state.reply=r=>ready(r);
 await assert.rejects(f.controller.perform('confirm'),/Confirm only after/);
 await assert.rejects(f.controller.perform('confirm',{confirmed:true}),/No matching recent copy/);
 await f.controller.perform('copy');const r=await f.controller.perform('confirm',{confirmed:true});
 assert.equal(r.delivery,'USER_CONFIRMED');assert.equal(f.calls.at(-1).copyId,'copy-a');
});
test('multiple projects retain independent copy receipts',async()=>{
 const f=fixture();f.state.reply=r=>ready(r,r.context.url.includes('abcdefgh')?'a':'b',r.context.url.includes('abcdefgh')?'copy-a':'copy-b');
 await f.controller.perform('copy');
 f.state.tab.url='https://chatgpt.com/c/ijklmnop';f.state.tab.id=2;await f.controller.perform('copy');
 f.state.tab.url='https://chatgpt.com/c/abcdefgh';f.state.tab.id=1;
 const r=await f.controller.perform('confirm',{confirmed:true});assert.equal(r.jobId,'a');assert.equal(r.delivery,'USER_CONFIRMED');
 assert.equal(Object.keys(f.api.storage.session.data.copies).length,2);
});
test('a newer job or copy invalidates the old extension confirmation receipt',async()=>{
 const f=fixture();f.state.reply=r=>ready(r);await f.controller.perform('copy');
 f.state.reply=r=>ready(r,'new-job','new-copy');
 await assert.rejects(f.controller.perform('confirm',{confirmed:true}),/No matching recent copy/);
});
test('native refusal is propagated without fallback to another buffer',async()=>{
 const f=fixture();f.state.reply=()=>({version:1,ok:false,message:'Different tab binding'});
 await assert.rejects(f.controller.perform('copy'),/Different tab binding/);assert.equal(f.calls.length,1);
});
test('lost or invalid native response does not fabricate success',async()=>{
 for(const reply of [()=>{throw new Error('gone');},()=>null,()=>({version:9,ok:true}),()=>({version:1})]) {
  const f=fixture();f.state.reply=reply;await assert.rejects(f.controller.perform('capture'));
 }
});
test('auto-load is off without explicit consent and optional permission',async()=>{
 const f=fixture();await f.controller.automatic();assert.equal(f.calls.length,0);
 await assert.rejects(f.controller.perform('auto',{enabled:true}),/consent/);
 await assert.rejects(f.controller.perform('auto',{enabled:true,confirmed:true}),/permission/);
 f.state.tabs=true;await f.controller.perform('auto',{enabled:true,confirmed:true});assert.equal(f.api.storage.local.data.auto,true);
});
test('auto does not send unrelated browsing to the native host',async()=>{
 const f=fixture();f.state.tabs=true;f.api.storage.local.data.auto=true;
 await f.controller.automatic();assert.equal(f.calls.length,0);
 await f.controller.perform('capture');f.calls.length=0;
 f.state.tab.url='https://example.com/private?secret=123';await f.controller.automatic();assert.equal(f.calls.length,0);
});
test('auto for tracked conversation requests guarded copy, including NOT READY',async()=>{
 const f=fixture();await f.controller.perform('capture');f.state.tabs=true;f.api.storage.local.data.auto=true;f.calls.length=0;
 await f.controller.automatic();assert.deepEqual(f.calls.map(x=>x.action),['check','copy']);assert.equal(f.calls[1].auto,true);
});
test('auto stops if optional tabs permission is revoked',async()=>{
 const f=fixture();await f.controller.perform('capture');f.api.storage.local.data.auto=true;f.calls.length=0;
 await f.controller.automatic();assert.equal(f.calls.length,0);
});
test('rebind is a separate explicit operation',async()=>{
 const f=fixture();await assert.rejects(f.controller.perform('rebind'),/Explicit rebind/);
 await f.controller.perform('rebind',{confirmed:true});assert.equal(f.calls.at(-1).action,'rebind');
});
test('simultaneous actions are serialized across check/write transactions',async()=>{
 const f=fixture();f.state.reply=async r=>{await new Promise(resolve=>setTimeout(resolve,5));return ready(r);};
 await Promise.all([f.controller.perform('copy'),f.controller.perform('copy')]);
 assert.deepEqual(f.calls.map(x=>x.action),['check','copy','check','copy']);
});
test('tracked route metadata has a bounded 64-entry history',async()=>{
 const f=fixture();f.api.storage.local.data.tracked=Array.from({length:64},(_,i)=>String(i));
 await f.controller.perform('capture');assert.equal(f.api.storage.local.data.tracked.length,64);
 assert.equal(f.api.storage.local.data.tracked[0],await digest((await f.controller.context()).profile+'\0'+(await route(f.state.tab.url)).canonical));
});
