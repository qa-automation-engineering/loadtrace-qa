import assert from 'node:assert/strict';
import { spawn, execFile } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, mkdir, writeFile, readFile, rm } from 'node:fs/promises';
import { createServer, request } from 'node:http';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { setTimeout as sleep } from 'node:timers/promises';
import { performance } from 'node:perf_hooks';

const binary = resolve(process.env.LOADTRACE_BIN ?? 'bin/loadtrace');
const evidence = resolve(process.env.PETCLINIC_EVIDENCE ?? 'test-output/petclinic');
const workspace = await mkdtemp(join(tmpdir(), 'loadtrace-petclinic-'));
const workload = resolve('examples/petclinic/workload.json');
const configPath = resolve('examples/petclinic/gate.json');
const history = join(evidence, 'history');
const owner = '/petclinic/api/owners/1';
const operation = 'GET /petclinic/api/owners/{id}';
const read = async path => JSON.parse(await readFile(path, 'utf8'));
const write = (path, value) => writeFile(path, JSON.stringify(value, null, 2) + '\n');

function loopback(value) {
  const url = new URL(value);
  assert.equal(url.protocol, 'http:');
  assert.equal(url.hostname, '127.0.0.1');
  return url.origin;
}

const healthy = loopback(process.env.PETCLINIC_HEALTHY);
const regressed = loopback(process.env.PETCLINIC_REGRESSED);
let upstream = healthy;
const proxy = createServer((incoming, outgoing) => {
  if (incoming.method !== 'GET' || incoming.url !== owner) {
    outgoing.writeHead(404).end();
    return;
  }
  const route = request(upstream + owner, {method: 'GET', timeout: 5000}, response => {
    outgoing.writeHead(response.statusCode, response.headers);
    response.pipe(outgoing);
  });
  route.on('timeout', () => route.destroy());
  route.on('error', () => outgoing.writeHead(502).end());
  route.end();
});
async function listen(server) {
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return server.address().port;
}
const proxyPort = await listen(proxy);
const reserve = createServer();
const runnerPort = await listen(reserve);
await new Promise(resolve => reserve.close(resolve));
const runnerURL = `http://127.0.0.1:${runnerPort}`;
const config = await read(configPath);
const scans = async () => {
  let command = 'docker';
  let args = ['compose', '-f', 'examples/petclinic/compose.yaml', 'exec', '-T', 'postgres', 'psql', '-U',
    'petclinic', '-d', 'petclinic', '-tAc', "select seq_scan from pg_stat_user_tables where relname = 'loadtrace_fixture'"];
  if (process.env.PETCLINIC_SCANS_HELPER) {
    command = process.env.PETCLINIC_SCANS_HELPER;
    args = [];
  }
  const {stdout} = await promisify(execFile)(command, args);
  assert.match(stdout.trim(), /^\d+$/);
  return Number(stdout.trim());
};

const runner = spawn(binary, ['serve'], {
  env: {...process.env, LOADTRACE_DB: join(workspace, 'runs.sqlite'), LOADTRACE_BIND: `127.0.0.1:${runnerPort}`,
    LOADTRACE_TARGETS: JSON.stringify({petclinic:{origin:`http://127.0.0.1:${proxyPort}`}})},
  stdio: 'inherit'
});
const startedAt = performance.now();

async function ready() {
  for (let attempt = 0; attempt < 75; attempt++) {
    assert.equal(runner.exitCode, null, 'LoadTrace runner exited before readiness');
    try {
      if ((await fetch(runnerURL + '/health', {signal: AbortSignal.timeout(700)})).ok) return;
    } catch {}
    await sleep(200);
  }
  throw new Error('LoadTrace runner did not become ready');
}

async function gate(args, wanted, url = runnerURL) {
  const child = spawn(binary, ['gate', ...args], {env:{...process.env, LOADTRACE_URL:url}, stdio:'inherit'});
  const [code] = await once(child, 'exit');
  assert.equal(code, wanted, `gate ${args.join(' ')}`);
}
async function requestOwner(origin) {
  const response = await fetch(origin + owner, {signal:AbortSignal.timeout(8000)});
  assert.equal(response.status, 200);
  return response.json();
}
const observations = [];
async function measure(name, {policy = configPath, directory = history, expected, code = 0, mode = 'block', url = runnerURL} = {}) {
  const output = join(evidence, name);
  await gate(['--config', policy, '--workload', workload, '--history', directory, '--mode', mode,
    '--output', output, '--revision', process.env.GITHUB_SHA ?? name], code, url);
  const verdictFile = join(output, 'gate.json');
  const r = await read(verdictFile);
  assert.equal(r.status, expected, name);
  observations.push({name, status:r.status, controls:r.controls, metrics:r.candidate.operations?.[operation], findings:r.findings});
  await write(join(evidence, 'progress.json'), observations);
  return r;
}

try {
  await mkdir(history, {recursive:true});
  await mkdir(join(evidence, 'no-baseline'), {recursive:true});
  await ready();
  const api = await fetch(healthy + '/petclinic/v3/api-docs', {signal:AbortSignal.timeout(8000)});
  assert.equal(api.status, 200);
  const paths = (await api.json()).paths;
  assert.ok(Object.entries(paths).some(([path, value]) => /\/api\/owners\/\{[^}]+\}$/.test(path) && value.get));
  const baselineOwner = await requestOwner(healthy);
  assert.equal(baselineOwner.id, 1);
  assert.deepEqual(await requestOwner(regressed), baselineOwner);
  for (let n = 0; n < 20; n++) await requestOwner(healthy);
  const before = await scans();

  for (let i = 1; i <= 5; i++) {
    const dir = join(evidence, `baseline-${i}`);
    await gate(['--config', configPath, '--workload', workload, '--mode', 'baseline', '--output', dir,
      '--revision', process.env.GITHUB_SHA ?? `baseline-${i}`], 0);
    await write(join(history, `run-${i}.json`), await read(join(dir, 'baseline.json')));
  }
  for (let i = 1; i <= 3; i++) {
    await measure(`unchanged-${i}`, {expected:'passed'});
  }
  const afterHealthy = await scans();

  upstream = regressed;
  for (let n = 0; n < 20; n++) await requestOwner(regressed);
  const regression = await measure('regressed', {expected:'regression', code:2});
  assert.ok(regression.findings.some(f => f.rule === 'history' && f.confirmed), 'must confirm application regression');
  await sleep(1200);
  const afterRegressed = await scans();
  assert.ok(afterRegressed - afterHealthy >= 20 * regression.candidate.operations[operation].count,
    'database scan counts must independently confirm the extra SQL work');
  assert.deepEqual(await requestOwner(regressed), baselineOwner);

  const historyOnly = join(evidence, 'history-only-config.json');
  const budgetOnly = join(evidence, 'budget-only-config.json');
  await write(historyOnly, {...config, budget:'off', budgets:{}});
  await write(budgetOnly, {...config, budgets:{[operation]:{p95_ms:0.1}}});
  await measure('history-only', {policy:historyOnly, expected:'regression', code:2});
  const replayStart = performance.now();
  await gate(['--replay', join(evidence,'regressed'), '--output', join(evidence,'replay')], 0);
  const replaySeconds = (performance.now() - replayStart)/1000;
  assert.equal((await read(join(evidence,'replay','gate.json'))).status, 'regression');
  upstream = healthy;
  await measure('restored', {expected:'passed'});
  const budgetBreach = await measure('budget-only-breach', {policy:budgetOnly, expected:'regression', code:2});
  assert.equal(budgetBreach.controls.history.status, 'passed');
  assert.ok(budgetBreach.findings.some(f => f.rule === 'budget' && f.confirmed));

  await measure('no-history', {directory:join(evidence,'no-baseline'), expected:'insufficient_data', mode:'observe'});
  await gate(['--config',configPath,'--workload',workload,'--history',join(evidence,'no-baseline'),
    '--output',join(evidence,'no-history-strict'),'--mode','block','--fail-insufficient=true'], 3);
  assert.equal((await read(join(evidence,'no-history-strict','gate.json'))).status, 'insufficient_data');
  const unused = createServer();
  const offlinePort = await listen(unused);
  await new Promise(resolve => unused.close(resolve));
  await measure('unavailable-runner', {url:`http://127.0.0.1:${offlinePort}`, expected:'execution_error', code:1});
  await write(join(evidence,'pilot-results.json'), {
    upstream:'d8026bb5bcc58145b95a66a7f8e7694f0fae142f', postgres:'16.8', observations,
    sequentialScans:{before, afterHealthy, afterRegressed}, replaySeconds, totalSeconds:(performance.now()-startedAt)/1000,
    unchangedChecks:3, falseBlocks:0
  });
} finally {
  if (runner.exitCode === null && runner.signalCode === null) {
    const stopped = once(runner, 'exit');
    runner.kill();
    await stopped;
  }
  proxy.closeAllConnections();
  await new Promise(resolve => proxy.close(resolve));
  await rm(workspace, {recursive:true, force:true});
}
