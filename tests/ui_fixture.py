#!/usr/bin/env python3
"""Rendered extension popup fixture. NOT installed Edge/native-app acceptance.

The connected Browser surface is read-only and cannot navigate a container page;
this test uses a real local Chromium rendering with an explicitly mocked Chrome API.
No owner browser/profile/clipboard or external website is accessed.
"""
from __future__ import annotations
import argparse
import functools
import http.server
import json
import pathlib
import shutil
import threading
from playwright.sync_api import sync_playwright

ROOT = pathlib.Path(__file__).resolve().parents[1]
MOCK = r"""
window.fixture={calls:[],ready:false,copied:false,sent:false,fail:false,auto:false};
window.chrome={
 runtime:{id:'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',async sendMessage(q){
  fixture.calls.push(q);
  if(fixture.fail)return {version:1,ok:false,message:'Synthetic connection refusal; no write occurred.'};
  if(q.action==='capture'){fixture.ready=false;fixture.copied=false;fixture.sent=false;}
  if(q.action==='copy')fixture.copied=true;
  if(q.action==='confirm')fixture.sent=true;
  if(q.action==='auto')fixture.auto=q.enabled;
  return {version:1,ok:true,jobId:'0123456789abcdef0123456789abcdef',copyId:fixture.copied?'receipt-a':'',
   pageTitle:'Synthetic fixture — Project A',displayUrl:'https://chatgpt.com/c/fixture-only',
   available:fixture.ready,canConfirm:fixture.copied,autoClipboard:fixture.auto,
   delivery:fixture.sent?'USER_CONFIRMED':fixture.copied?'COPIED':'NOT_COPIED',
   message:fixture.sent?'Marked sent by your explicit confirmation. Not server-verified.':fixture.ready?'The matching output is ready. Copy it, paste it into the conversation, then confirm only after sending.':'NOT READY — this fixture job is still running.'};
 }},permissions:{async request(){return true;}}
};
"""
class Quiet(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *args): pass

def run(out: pathlib.Path, executable: str, dom_fixture: bool = False) -> dict:
    out.mkdir(parents=True, exist_ok=False)
    handler = functools.partial(Quiet, directory=str(ROOT))
    server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    checks: list[str] = []
    console_errors: list[str] = []
    def passed(name): checks.append(name)
    result = {"scope":"Real rendered Chromium / mocked Chrome API fixture; not Edge Native Messaging, Win32 UI, or live clipboard proof.","checks":checks,"status":"FAIL","cleanup":"NOT_RUN","mode":"isolated-about-blank-DOM-fixture" if dom_fixture else "real-page-navigation"}
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch(executable_path=executable, headless=True)
            result['browser']=browser.version
            context = browser.new_context(viewport={"width":408,"height":900},color_scheme='light')
            page = context.new_page()
            page.on('pageerror', lambda error:console_errors.append(str(error)))
            if dom_fixture:
                # No navigation, network-policy changes, origin substitution or browser
                # flags. Render supplied source bytes as a separately labeled DOM fixture.
                html=(ROOT/'edge-extension/popup.html').read_text(encoding='utf-8')
                html=html.replace('<link rel="stylesheet" href="popup.css">','')
                html=html.replace('<script type="module" src="popup.js"></script>','')
                page.set_content(html)
                page.add_style_tag(content=(ROOT/'edge-extension/popup.css').read_text(encoding='utf-8'))
                page.evaluate(MOCK)
                page.add_script_tag(type='module',content=(ROOT/'edge-extension/popup.js').read_text(encoding='utf-8'))
            else:
                page.add_init_script(MOCK)
                page.goto(f'http://127.0.0.1:{server.server_port}/edge-extension/popup.html',wait_until='networkidle')
            page.get_by_role('heading',name='Not ready',exact=True).wait_for()
            assert page.locator('#copy').is_disabled()
            assert page.locator('#confirm').is_disabled()
            passed('pending output and unconfirmed delivery controls are disabled')
            assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
            passed('408px light popup has no horizontal overflow')
            page.screenshot(path=str(out/'popup-not-ready-light.png'),full_page=True)
            page.locator('#capture').click()
            assert page.evaluate('fixture.calls.at(-1).action')=='capture'
            assert not page.evaluate("fixture.calls.some(q=>['run','shell','eval'].includes(q.action))")
            passed('capture invokes capture only, never command execution')
            page.evaluate('fixture.ready=true')
            page.locator('#refresh').click()
            page.get_by_role('heading',name='Result ready',exact=True).wait_for()
            assert page.locator('#copy').is_enabled()
            passed('ready result enables copy after refresh')
            page.locator('#copy').click()
            page.wait_for_function('fixture.copied')
            assert page.locator('#confirm').is_disabled()
            passed('copy alone cannot confirm delivery')
            page.locator('#attest').check()
            assert page.locator('#confirm').is_enabled()
            passed('explicit pasted-and-sent attestation enables confirmation')
            page.screenshot(path=str(out/'popup-ready-light.png'),full_page=True)
            page.locator('#confirm').click()
            page.get_by_role('heading',name='Marked sent',exact=True).wait_for()
            assert page.evaluate('fixture.calls.at(-1).confirmed') is True
            passed('confirmation is an explicit request and labeled user-confirmed')
            page.get_by_text('Routing & setup',exact=True).click()
            page.locator('#auto').check()
            page.wait_for_function('fixture.auto')
            assert page.evaluate('fixture.calls.at(-1).confirmed') is True
            passed('auto-loading requires a user option with explicit consent')
            page.on('dialog',lambda dialog:dialog.dismiss())
            before=page.evaluate('fixture.calls.length')
            page.locator('#rebind').click()
            assert page.evaluate('fixture.calls.length')==before
            passed('cancelled rebind confirmation emits no request')
            page.evaluate('fixture.fail=true')
            page.locator('#refresh').click()
            page.locator('#error').wait_for(state='visible')
            assert 'no write occurred' in page.locator('#error').inner_text()
            passed('native refusal is visible and not converted to success')
            page.screenshot(path=str(out/'popup-refusal-light.png'),full_page=True)
            page.evaluate('fixture.fail=false')
            page.locator('#refresh').click()
            context.set_default_timeout(5000)
            page.emulate_media(color_scheme='dark',reduced_motion='reduce')
            page.screenshot(path=str(out/'popup-dark-expanded.png'),full_page=True)
            assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
            passed('dark expanded settings remain within viewport')
            # Verify body and status text contrast against their own computed backgrounds.
            contrasts=page.evaluate("""() => {
              const rgb=s=>s.match(/[\\d.]+/g).slice(0,3).map(Number);
              const lum=a=>a.map(v=>{v/=255;return v<=.04045?v/12.92:((v+.055)/1.055)**2.4}).reduce((n,v,i)=>n+v*[.2126,.7152,.0722][i],0);
              const ratio=(a,b)=>(Math.max(a,b)+.05)/(Math.min(a,b)+.05);
              const body=getComputedStyle(document.body),message=getComputedStyle(document.getElementById('message'));
              return [ratio(lum(rgb(body.color)),lum(rgb(body.backgroundColor))),ratio(lum(rgb(message.color)),lum(rgb(body.backgroundColor)))];
            }""")
            assert all(value>=4.5 for value in contrasts),contrasts
            passed('dark body and status text contrast at least 4.5:1')
            page.set_viewport_size({'width':340,'height':800})
            assert page.evaluate('document.documentElement.scrollWidth <= innerWidth')
            passed('340px popup does not overflow horizontally')
            page.locator('#refresh').focus()
            assert page.locator('#refresh').evaluate('e=>document.activeElement===e')
            passed('keyboard-focusable native button controls')
            assert not console_errors,console_errors
            passed('no uncaught browser JavaScript exceptions')
            result['contrastRatios']=contrasts
            context.close();browser.close()
            result['status']='PASS'
    finally:
        server.shutdown();server.server_close();thread.join(timeout=3)
        result['cleanup']='PASS' if not thread.is_alive() else 'FAIL'
        result['scenarios']=len(checks)
        result['pageErrors']=console_errors
        (out/'ui-fixture.json').write_text(json.dumps(result,indent=2)+'\n',encoding='utf-8')
    return result

if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--out',type=pathlib.Path,required=True)
    parser.add_argument('--dom-fixture',action='store_true',help='explicit separate DOM-only fixture; not successful URL navigation or installed extension proof')
    parser.add_argument('--browser',default=shutil.which('chromium') or '')
    args=parser.parse_args()
    if not args.browser:parser.error('Supply the installed local Chromium path with --browser; no browser is downloaded.')
    print(json.dumps(run(args.out,args.browser,args.dom_fixture),indent=2))
