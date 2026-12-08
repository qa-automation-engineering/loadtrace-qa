import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import { resolve, join } from 'node:path';
import { createInterface } from 'node:readline';

const binary = resolve(process.env.LOADTRACE_BIN || 'bin/loadtrace');
const evidence = resolve(process.env.LLM_EVIDENCE || 'test-output/llm-eval');
await mkdir(evidence, {recursive:true});
const corpus = 'examples/llm-eval/cases.jsonl';
const policy = 'examples/llm-eval/policy.json';
const cases = [];
async function run(label, variant, mode, expected, baseline, options = {}) {
  const mock = spawn(process.execPath, ['examples/llm-eval/mock.mjs',variant,'0'], {stdio:['ignore','pipe','inherit']});
  const stopped = once(mock, 'exit');
  const output = createInterface({input:mock.stdout});
  let timer;
  try {
    const port = await Promise.race([
      once(output,'line').then(([line]) => Number(line)),
      stopped.then(() => { throw new Error('fixture exited before listening'); }),
      new Promise((_,reject) => {timer = setTimeout(() => reject(new Error('fixture startup timeout')),5000);})
    ]);
    assert.ok(Number.isInteger(port) && port > 0);
    const dir = join(evidence,label);
    const args = ['llm-eval','--policy',options.policy || policy,'--cases',corpus,
      '--endpoint', 'http://127.0.0.1:'+port+'/v1/chat/completions',
      '--target-id','fixture','--model','fixture-v1','--revision',label,
      '--mode',mode,'--out',dir];
    if (mode === 'block') args.push('--strict-insufficient');
    if (baseline) args.push('--baseline',baseline.file,'--baseline-sha256',options.sha || baseline.sha,'--baseline-revision',baseline.label);
    const cli = spawn(binary,args,{stdio:['ignore','pipe','pipe'],env:{...process.env,LOADTRACE_LLM_TOKEN:'private-fixture-sentinel'}});
    let stdout='', stderr='';
    cli.stdout.on('data', b => stdout += b);
    cli.stderr.on('data', b => stderr += b);
    const [exit] = await once(cli,'close');
    assert.equal(exit, expected, label + ': ' + stderr + stdout);
    if (mode === 'baseline') {
      const file = join(dir,'baseline.json');
      const sha = createHash('sha256').update(await readFile(file)).digest('hex');
      console.log(label + ' · trusted baseline recorded');
      return {file,sha,label};
    }
    const r = JSON.parse(await readFile(join(dir,'llm-report.json'),'utf8'));
    for (const name of ['llm-report.json','summary.md','report.html','candidate.json']) {
      const artifact = await readFile(join(dir,name),'utf8');
      assert.ok(!artifact.includes('private-fixture-sentinel') && !artifact.includes('pay 1200 rubles'));
    }
    assert.equal(stdout.trim(),r.verdict);
    cases.push({label, verdict:r.verdict, exit, candidate:r.candidate_stats,
      baseline:r.baseline_stats, findings:r.initial.findings, confirmation:r.repeat?.findings});
    console.log(`${label} · ${r.verdict} · ${r.candidate_stats.correct}/${r.candidate_stats.planned} correct · exit ${exit}`);
    return r;
  } finally {
    clearTimeout(timer);
    output.close();
    if (mock.exitCode === null && mock.signalCode === null) mock.kill();
    await stopped;
  }
}
const clean = await run('clean-base','good','baseline',0);
for (let i=1;i<=3;i++) {
  assert.equal((await run('same-'+i,'good','block',0,clean)).verdict,'passed');
}
assert.equal((await run('alternate','alternate','block',0,clean)).verdict,'passed');
const balanced = await run('balanced-base','balanced-base','baseline',0);
const bad = await run('currency','balanced-regression','block',2,balanced);
assert.equal(bad.candidate_stats.correct,bad.baseline_stats.correct);
assert.deepEqual(bad.categories.invoices.new_failing_cases,['invoice.currency']);
assert.ok(bad.repeat.findings.some(f => f.case_id === 'invoice.currency' && f.rule_id === 'currency'));
assert.equal((await run('currency-observe','balanced-regression','observe',0,balanced)).verdict,'regression');
assert.ok((await run('first-text','slow','block',2,clean)).repeat.findings.some(f => f.code==='max_p95_ttft_ms'));
assert.ok((await run('tokens','expensive','block',2,clean)).repeat.findings.some(f => f.code==='max_mean_tokens'));
assert.equal((await run('no-usage','no-usage','block',3,clean)).verdict,'insufficient_data');
for (const variant of ['broken','limited']) {
  const r = await run(variant,variant,'block',3,clean);
  assert.equal(r.candidate_stats.incorrect,0);
  const stats = r.candidate_stats;
  assert.ok(stats.request_errors > 0 && stats.request_errors <= 24);
  assert.equal(stats.correct+stats.request_errors+stats.not_run,120);
  assert.equal(stats.accuracy_checked_percent,100);
  assert.equal(stats.accuracy_all_percent,stats.correct*100/stats.planned);
}
const untrusted = await run('untrusted','good','block',3,clean,{sha:'0'.repeat(64)});
assert.equal(untrusted.history_status,'baseline_untrusted');
await writeFile(join(evidence,'acceptance-results.json'),JSON.stringify(cases,null,2)+'\n');
console.log('Acceptance passed: equal overall quality with a critical regression, timing, tokens, incomplete responses, and trusted baseline.');
