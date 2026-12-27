#!/usr/bin/env python3
"""Offline cross-build of the actual Windows executables. Never runs them here."""
from __future__ import annotations
import argparse
import json
import os
import pathlib
import struct
import subprocess
import sys
from identity import inventory, digest, sha

ROOT=pathlib.Path(__file__).resolve().parents[1]

def build(out: pathlib.Path) -> dict:
    out=out.resolve()
    out.mkdir(parents=True,exist_ok=False)
    env={**os.environ,'GOOS':'windows','GOARCH':'amd64','CGO_ENABLED':'0','GOTOOLCHAIN':'local','GOPROXY':'off','GOSUMDB':'off'}
    compiler=subprocess.check_output(['go','version'],cwd=ROOT,env=env,text=True).strip()
    source=digest(inventory(ROOT))
    targets=[('ClipboardRouter.exe','./cmd/clipboard-router',2,True),('nw-clipboard-router.exe','./cmd/nw-clipboard-router',3,False)]
    files=[];commands=[]
    for name,package,subsystem,gui in targets:
        flags='-s -w -buildid=' + (' -H=windowsgui' if gui else '')
        command=['go','build','-trimpath','-buildvcs=false','-ldflags',flags,'-o',str(out/name),package]
        result=subprocess.run(command,cwd=ROOT,env=env,text=True,capture_output=True)
        commands.append({'package':package,'flags':flags,'exitCode':result.returncode,'stdout':result.stdout,'stderr':result.stderr})
        if result.returncode: raise RuntimeError(f'{package} build failed:\n{result.stderr}')
        data=(out/name).read_bytes()
        if data[:2]!=b'MZ':raise RuntimeError(f'{name} is not a PE executable')
        pe=struct.unpack_from('<I',data,0x3c)[0]
        if data[pe:pe+4]!=b'PE\0\0':raise RuntimeError('Invalid PE signature')
        machine=struct.unpack_from('<H',data,pe+4)[0]
        magic=struct.unpack_from('<H',data,pe+24)[0]
        observed=struct.unpack_from('<H',data,pe+24+68)[0]
        if (machine,magic,observed)!=(0x8664,0x20b,subsystem):raise RuntimeError(f'Unexpected PE architecture/subsystem for {name}')
        files.append({'path':name,'bytes':len(data),'sha256':sha(out/name),'machine':'AMD64','pe':'PE32+','subsystem':'WINDOWS_GUI' if gui else 'WINDOWS_CONSOLE'})
    report={'schemaVersion':1,'product':'app-clipboard-router','version':'0.1.0','compiler':compiler,'target':'windows/amd64','sourceDigest':source,'buildStatus':'PASS','nativeExecution':'NOT_RUN_BY_BUILD','environment':{key:env[key] for key in ['GOOS','GOARCH','CGO_ENABLED','GOTOOLCHAIN','GOPROXY','GOSUMDB']},'commands':commands,'files':files}
    (out/'build-record.json').write_text(json.dumps(report,indent=2)+'\n',encoding='utf-8')
    return report

if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--out',type=pathlib.Path,required=True)
    args=parser.parse_args()
    try: print(json.dumps(build(args.out),indent=2))
    except Exception as error: print(str(error),file=sys.stderr);sys.exit(1)
