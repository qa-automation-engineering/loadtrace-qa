import assert from 'node:assert/strict';
import { mkdir, writeFile } from 'node:fs/promises';
import { setTimeout as sleep } from 'node:timers/promises';

const base = process.env.LOADTRACE_URL || 'http://127.0.0.1:8080';
const out = process.env.ACCEPTANCE_OUTPUT || 'test-output';
const rounds = Number(process.env.ACCEPTANCE_ROUNDS || 3);
await mkdir(out, { recursive: true });

async function api(path, method = 'GET', body, headers = {}) {
  const response = await fetch(base + '/api/v1' + path, { method, headers: { 'Content-Type': 'application/json', ...headers }, body: body && JSON.stringify(body) });
  assert.ok(response.ok, `${method} ${path}: ${response.status} ${response.ok ? '' : await response.text()}`);
  return response.json();
}

async function wait(id) {
  const expires = performance.now() + 45000;
  while (performance.now() < expires) {
    const run = await api('/runs/' + id);
    if (!['running', 'queued'].includes(run.state)) return run;
    await sleep(350);
  }
  throw new Error('run timeout');
}

async function execute(demo, threshold) {
  const config = { target:'demo', demo, profile:'ramp', rate:35, seconds:9, max_p99_ms:threshold };
  const run = await api('/runs', 'POST', config);
  const result = await wait(run.id);
  assert.equal(result.state,'completed',result.error);
  assert.ok(result.overall.count > 30);
  assert.ok(result.observations?.length);
  return result;
}

const rules = {
  pool: ['Connection pool saturation', o => o.max_wait_ms],
  nplus: ['Repeated SQL reads per request', o => o.sql_per_request],
  memory: ['Retained allocations are growing', o => o.retained_bytes],
  loop: ['Event loop lag', o => o.synchronous_work_ms],
};

const results = [];
for (const [demo, [diagnosis, measure]] of Object.entries(rules)) {
  for (let round=1; round<=rounds; round++) {
    // Let abandoned demo requests drain before starting a fresh paired case.
    const fixed = await execute(demo + '-fixed', demo==='pool' ? 800 : 0);
    const degraded = await execute(demo, demo==='pool' ? 800 : 0);
    const peak = run => Math.max(...run.observations.map(measure));
    assert.ok(peak(degraded)>peak(fixed), `${demo}: control did not improve measured evidence`);
    assert.ok(degraded.findings.some(f=>f.title===diagnosis && f.evidence.length), `${demo}: missing diagnosis: ${JSON.stringify(degraded.findings)}`);
    assert.ok(!fixed.findings.some(f=>f.title===diagnosis));
    if (demo==='pool') {
      assert.equal(fixed.sla,'pass');
      assert.equal(degraded.sla,'fail');
    }
    const comparison = await api('/runs/' + degraded.id + '/compare?baseline=' + fixed.id);
    assert.ok(comparison.comparable);
    results.push({ demo, round, fixed, degraded, comparison });
    await writeFile(out + '/paired-runs.json', JSON.stringify(results,null,2));
    console.log(`${demo} ${round}/${rounds}: p99 ${fixed.overall.p99.toFixed(2)} → ${degraded.overall.p99.toFixed(2)} ms; evidence ${peak(fixed).toFixed(2)} → ${peak(degraded).toFixed(2)}`);
    if (demo==='pool') await sleep(2300);
  }
}

const example = results[0];
for(const format of ['html','md','pdf']){
  const response=await fetch(base+'/api/v1/runs/'+example.degraded.id+'/report/'+format+'?baseline='+example.fixed.id);
  assert.ok(response.ok);
  const bytes=Buffer.from(await response.arrayBuffer());
  assert.ok(bytes.length>100);
  if(format==='pdf')assert.match(bytes.subarray(0,8).toString(),/^%PDF-/);
  await writeFile(out+'/pool-report.'+format,bytes);
}

const headers = {'Idempotency-Key':crypto.randomUUID()};
const config = { target:'demo', demo:'pool-fixed', profile:'stress', rate:30, seconds:30 };
const active = await api('/runs','POST',config,headers);
assert.equal((await api('/runs','POST',config,headers)).id,active.id);
const queued = await api('/runs','POST',config);
await api('/runs/'+queued.id+'/cancel','POST',{});
assert.equal((await wait(queued.id)).state,'cancelled');
while ((await api('/runs/'+active.id)).state==='queued') await sleep(50);
await api('/runs/'+active.id+'/cancel','POST',{});
assert.equal((await wait(active.id)).state,'cancelled');
console.log('Exports, idempotency, queued cancellation and running cancellation passed.');
