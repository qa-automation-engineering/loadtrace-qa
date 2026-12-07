import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { mkdir, writeFile, readFile, mkdtemp } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { tmpdir } from 'node:os';
import { setTimeout as sleep } from 'node:timers/promises';
import { performance } from 'node:perf_hooks';

const bin = resolve(process.env.LOADTRACE_BIN ?? 'bin/loadtrace');
const jar = resolve(process.env.WIREMOCK_JAR ?? '');
assert.ok(process.env.WIREMOCK_JAR, 'set WIREMOCK_JAR to the WireMock standalone JAR');
const tmp = await mkdtemp(join(tmpdir(), 'loadtrace-gate-'));
const evidence = resolve(process.env.GATE_PILOT_OUTPUT ?? 'test-output/gate-pilot');
const history = join(evidence, 'history');
const origin = 'http://127.0.0.1:19501';
const runnerURL = 'http://127.0.0.1:19502';
await mkdir(history, {recursive:true});
await mkdir(join(tmp,'mappings'), {recursive:true});
const write = (path, value) => writeFile(path, JSON.stringify(value, null, 2));
const read = async path => JSON.parse(await readFile(path, 'utf8'));
const config = join(evidence,'pilot-config.json');
const workload = join(evidence,'pilot-workload.json');
await write(config, {environment:'wiremock-local-linux-v1',target:'wiremock',profile:'ramp',
  rate:70,seconds:6,operations:{'step-1':'GET /api/orders/{id}'},rate_tolerance_percent:20,include_public_workload:true});
await write(workload, {openapi:'3.1.0',paths:{'/api/orders/1':{get:{}}}});

async function wait(url,child){
  for(let i=0;i<60;i++){
    assert.equal(child.exitCode,null,`service exited before readiness: ${url}`);
    try { if((await fetch(url,{signal:AbortSignal.timeout(600)})).ok) return; } catch {}
    await sleep(200);
  }
  throw new Error(`readiness timeout: ${url}`);
}

async function stop(child){
  if(child && child.exitCode===null && child.signalCode===null){
    const exited=once(child,'exit');child.kill();await exited;
  }
}

let target;
async function startTarget(delay){
  await stop(target);
  await write(join(tmp,'mappings','order.json'),{request:{method:'GET',url:'/api/orders/1'},
    response:{status:200,jsonBody:{id:'1',status:'open'},fixedDelayMilliseconds:delay}});
  target=spawn('java',['-Xmx192m','-jar',jar,'--bind-address','127.0.0.1','--port','19501','--root-dir',tmp,'--disable-banner'],{stdio:'ignore'});
  await wait(`${origin}/api/orders/1`,target);
  for(let i=0;i<15;i++) await fetch(`${origin}/api/orders/1`).then(r=>r.arrayBuffer());
}

async function gate(args,wantedCode){
  const task=spawn(bin,['gate',...(args.includes('--replay')?[]:['--workload',workload]),...args],
    {env:{...process.env,LOADTRACE_URL:runnerURL},stdio:'inherit'});
  const [code]=await once(task,'exit');assert.equal(code,wantedCode);
}

const runner=spawn(bin,['serve'],{env:{...process.env,LOADTRACE_DB:join(tmp,'runs.sqlite'),
  LOADTRACE_BIND:'127.0.0.1:19502',LOADTRACE_TARGETS:JSON.stringify({wiremock:{origin}})},stdio:'inherit'});
const observations=[];
try{
  await startTarget(0);
  await wait(`${runnerURL}/health`,runner);
  for(let i=1;i<=5;i++){
    const dir=join(evidence,`baseline-${i}`);
    await gate(['--config',config,'--mode','baseline','--output',dir,'--revision',`main-${i}`],0);
    await write(join(history,`run-${i}.json`),await read(join(dir,'baseline.json')));
  }
  for(const [name,delay,status,code] of [['unchanged',0,'passed',0],['regressed',120,'regression',2],['restored',0,'passed',0]]){
    await startTarget(delay);
    const dir=join(evidence,name);
    await gate(['--config',config,'--history',history,'--output',dir,'--mode','block','--revision',name],code);
    const result=await read(join(dir,'gate.json'));
    assert.equal(result.status,status);
    assert.equal(result.baseline.length,5);
    observations.push({name,delay,status,run:result.candidate.id,operations:result.candidate.operations,findings:result.findings});
  }
  await startTarget(120);
  const started=performance.now();
  await gate(['--replay',join(evidence,'regressed'),'--output',join(evidence,'replay'),'--revision','local-replay'],0);
  const reproduced=await read(join(evidence,'replay','gate.json'));
  assert.equal(reproduced.status,'regression');
  await write(join(evidence,'pilot-results.json'),{observations,replaySeconds:(performance.now()-started)/1000,status:reproduced.status});
  console.log('Gate pilot verified: unchanged passes, regression blocks, fix passes, downloaded evidence reproduces the regression.');
} finally {
  await stop(target);
  await stop(runner);
}
