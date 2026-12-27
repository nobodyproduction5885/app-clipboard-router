#!/usr/bin/env python3
"""Execute source-owned gates and retain all raw tool outputs. No fake native PASS."""
from __future__ import annotations
import argparse
import json
import os
import pathlib
import re
import subprocess
import sys
import time
from identity import inventory, digest, sha
from build import build

ROOT=pathlib.Path(__file__).resolve().parents[1]

def qualify(out: pathlib.Path, race: bool) -> dict:
    out=out.resolve();out.mkdir(parents=True,exist_ok=False)
    env={**os.environ,'GOTOOLCHAIN':'local','GOPROXY':'off','GOSUMDB':'off'}
    report={'schemaVersion':1,'product':'app-clipboard-router','sourceDigest':digest(inventory(ROOT)),'scope':'Portable source engineering and cross-compiled PE artifacts; not Windows native product acceptance.','checks':[],'status':'FAIL','nativeAcceptance':'NOT_RUN','raceEnabled':race}
    def run(name,args, extra=None, acceptable=(0,)):
        start=time.monotonic();r=subprocess.run(args,cwd=ROOT,env={**env,**(extra or {})},capture_output=True)
        # Preserve the emitted bytes before parsing. Go and Node emit UTF-8;
        # the Windows locale must not turn their diagnostics into mojibake.
        (out/(name+'.stdout.txt')).write_bytes(r.stdout)
        (out/(name+'.stderr.txt')).write_bytes(r.stderr)
        report['checks'].append({'id':name,'command':args,'exitCode':r.returncode,'elapsedSeconds':round(time.monotonic()-start,3),'status':'PASS' if r.returncode in acceptable else 'FAIL'})
        if r.returncode not in acceptable:raise RuntimeError(f'{name} failed; inspect retained output')
        return subprocess.CompletedProcess(r.args,r.returncode,r.stdout.decode('utf-8'),r.stderr.decode('utf-8'))
    try:
        run('go-version',['go','version']);run('node-version',['node','--version'])
        files=sorted(str(p.relative_to(ROOT)) for p in ROOT.rglob('*.go') if not any(x in p.parts for x in ['dist','build','.artifacts']))
        fmt=run('format',['gofmt','-l',*files])
        if fmt.stdout.strip():raise RuntimeError('Source formatting failed; files listed in format.stdout.txt')
        args=['go','test','-json','-count=1','-coverprofile='+str(out/'core-coverage.out')]
        if race:args.append('-race')
        args.append('./internal/core')
        tests=run('go-tests',args)
        events=[json.loads(line) for line in tests.stdout.splitlines() if line.startswith('{')]
        passed={e['Test'] for e in events if e.get('Action')=='pass' and 'Test' in e}
        leaves=sorted(t for t in passed if not any(other.startswith(t+'/') for other in passed))
        report['goTests']={'leafPassed':len(leaves),'passedEvents':len(passed),'leafNames':leaves,'failed':sum(e.get('Action')=='fail' and 'Test' in e for e in events),'skipped':sum(e.get('Action')=='skip' and 'Test' in e for e in events)}
        cover=run('coverage',['go','tool','cover','-func='+str(out/'core-coverage.out')])
        match=re.search(r'total:.*?([\d.]+)%',cover.stdout)
        if not match:raise RuntimeError('Missing actual Go coverage total')
        report['goTests']['statementCoveragePercent']=float(match[1])
        if report['goTests']['statementCoveragePercent']<85:raise RuntimeError('Portable core coverage below 85% gate')
        run('portable-vet',['go','vet','./internal/core'])
        node=run('node-tests',['node','--test','--test-reporter=tap',*[str(p.relative_to(ROOT)) for p in sorted((ROOT/'tests').glob('*.test.js'))]])
        parsed={k:int(v) for k,v in re.findall(r'^# (tests|pass|fail|skipped|cancelled) (\d+)$',node.stdout,re.M)}
        if not parsed.get('tests') or parsed.get('fail') or parsed.get('skipped') or parsed.get('cancelled'):raise RuntimeError('Node tests are failed, empty or incomplete')
        report['extensionTests']=parsed
        winenv={'GOOS':'windows','GOARCH':'amd64','CGO_ENABLED':'0'}
        vet=run('windows-vet-raw',['go','vet','./...'],winenv,acceptable=(0,1))
        # The raw nonzero analyzer result remains visible. A reviewed diagnostic
        # gate is different from claiming the analyzer returned a clean exit.
        report['checks'][-1]['status']='NONZERO_DIAGNOSTICS' if vet.returncode else 'PASS'
        review=json.loads((ROOT/'docs/ffi-review.json').read_text(encoding='utf-8'))
        for path,expected in review['sourceHashes'].items():
            if sha(ROOT/path)!=expected:raise RuntimeError(f'FFI source changed after review: {path}')
        observed=[]
        for line in (vet.stdout+'\n'+vet.stderr).splitlines():
            if not line.strip() or line.startswith('# '):continue
            match=re.match(r'(.+\.go):(\d+):(\d+): (.+)',line)
            if not match:raise RuntimeError('Unrecognized native vet diagnostic: '+line)
            observed.append({'path':match[1].replace('\\','/'),'line':int(match[2]),'column':int(match[3]),'message':match[4]})
        if observed and sorted(observed,key=str)!=sorted(review['diagnostics'],key=str):raise RuntimeError('Native vet diagnostics differ from explicit source-bound FFI review')
        if vet.returncode and not observed:raise RuntimeError('Nonzero vet without reviewed diagnostics')
        report['nativeVet']={'rawExitCode':vet.returncode,'reviewedPointerDiagnostics':len(observed),'rawToolClean':vet.returncode==0,'runtimeAcceptance':'NOT_RUN'}
        report['checks'].append({'id':'native-vet-review-match','status':'PASS','scenarios':len(observed) or 1})
        binaries=build(out/'cross-build')
        report['crossBuild']=binaries
        report['checks'].append({'id':'windows-cross-build-and-pe-headers','status':'PASS','scenarios':2})
        if digest(inventory(ROOT))!=report['sourceDigest']:raise RuntimeError('Source changed during qualification')
        report['status']='PASS'
        report['cleanup']='PASS'
    except Exception as error:
        report['error']=str(error);report['cleanup']='OWNED_OUTPUT_RETAINED'
        raise
    finally:
        (out/'qualification-summary.json').write_text(json.dumps(report,indent=2)+'\n',encoding='utf-8')
    return report

if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--out',type=pathlib.Path,required=True)
    parser.add_argument('--no-race',action='store_true',help='Explicitly record that the race gate was not selected; not equivalent to a race-qualified result')
    args=parser.parse_args()
    try:
        result=qualify(args.out,not args.no_race)
        print(json.dumps({k:v for k,v in result.items() if k not in ['crossBuild','checks']},indent=2))
    except Exception as error:print(str(error),file=sys.stderr);sys.exit(1)
