import React, { useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';

type Summary = { count:number; p50:number; p90:number; p95:number; p99:number; rps:number; error_percent:number; dropped:number; http_4xx:number; http_5xx:number; network:number };
type Config = { target:string; demo?:string; scenario?:string; profile:string; rate:number; seconds:number; revision?:string; max_p99_ms?:number };
type Window = Summary & { at:string; slowest?: { operation:string; status:number; duration_ms:number }[] };
type Run = {
  id:string; sequence:number; state:string; sla:string; config:Config; error?:string; overall:Summary;
  windows?: Window[];
  findings?: {title:string; explanation:string; evidence:string[] | null; alternative:string; check:string}[];
  observations?: {id:string; at:string; pool_in_use:number; pool_limit:number; peak_queue:number; max_wait_ms:number; sql_per_request:number; retained_bytes:number; lag_ms:number}[];
  operations?: Record<string, Summary>; ai_review?:string;
};
type Comparison = { comparable:boolean; reason?:string; p99_delta_ms:number; p99_delta_percent:number | null };
type Scenario = { id:string; steps:unknown[] };
type ReviewPreview = { summary:Summary; windows:unknown[]; observations:unknown[] };
const api = '/api/v1';
const terminal = (state:string) => !['queued','running'].includes(state);
const ms = (value:number) => value.toLocaleString('en', { maximumFractionDigits:2 });
const errorText = (error:unknown) => error instanceof Error ? error.message : 'Unexpected error';

async function request<T>(path:string, init?:RequestInit):Promise<T> {
  const response = await fetch(api + path, init);
  if (!response.ok) {
    const body = await response.json().catch(() => ({}));
    throw new Error(body.message || `Request returned HTTP ${response.status}`);
  }
  return response.json();
}

function post<T>(path:string, body:unknown):Promise<T> {
  return request<T>(path, { method:'POST', headers:{ 'Content-Type':'application/json' }, body:JSON.stringify(body) });
}

const series = {
  p99: {label:'p99', unit:'ms'}, p95:{label:'p95', unit:'ms'}, p90:{label:'p90',unit:'ms'},
  p50:{label:'p50',unit:'ms'}, rps:{label:'Throughput',unit:'req/s'}, error_percent:{label:'Error share',unit:'%'},
};

function Chart({ windows, metric, selected, onSelect }: {
  windows: Window[]; metric: keyof typeof series; selected: string;
  onSelect: (at:string)=>void;
}) {
  const {label,unit}=series[metric];
  const max = Math.max(1, ...windows.map(point => point[metric]));
  const start = Date.parse(windows[0].at);
  const duration = Math.max(1000, Date.parse(windows.at(-1)!.at) - start);
  const points = windows.map(point => [50 + 580 * (Date.parse(point.at) - start) / duration, 84 - 64 * point[metric] / max]);
  const path = points.map(([x,y], i) => {
    const gap = i === 0 || Date.parse(windows[i].at) - Date.parse(windows[i-1].at) > 1000;
    return `${gap?'M':'L'}${x.toFixed(1)} ${y.toFixed(1)}`;
  }).join(' ');
  return <section className="chart" aria-label={label + ' by second'}>
    <h3>{label} <small>{unit}</small></h3>
    <svg viewBox="0 0 650 104" role="group" aria-label={label+' by one-second completion window'}>
      {[0,1,2].map(i => <g key={i}><line className="gridline" x1="50" x2="630" y1={84-i*32} y2={84-i*32}/><text x="0" y={88-i*32}>{ms(i*max/2)}</text></g>)}
      <path d={path} className="plot"/>
      {points.map(([x,y],i) => {
        const point=windows[i], active=point.at===selected;
        return <g key={point.at} role="button" className="chart-point" tabIndex={active?0:-1}
          aria-label={`${label} ${ms(point[metric])} ${unit}, ${point.count} requests, ${point.at}`} aria-pressed={active}
          onClick={()=>onSelect(point.at)} onKeyDown={event=>{if(event.key==='Enter'||event.key===' '){event.preventDefault();onSelect(point.at);}}}>
          {active && <line className="chart-crosshair" x1={x} x2={x} y1="17" y2="84"/>}
          <circle cx={x} cy={y} r={8} fill="transparent"/>
          <circle cx={x} cy={y} r={active?5:3} fill="#7150ab"/>
        </g>;
      })}
      <text x="50" y="101">0s</text><text x="605" y="101">{duration / 1000}s</text>
    </svg>
  </section>;
}

function RunTimeline({run}: {run:Run}) {
  const [picked,setPicked]=useState('');
  const [metric,setMetric]=useState<'p99'|'p95'|'p90'|'p50'>('p99');
  const windows=run.windows??[];
  if (!windows.length) return <p className="hint">Waiting for the first measured second.</p>;
  const selected=windows.find(point=>point.at===picked)??windows.reduce((peak, point)=>point[metric]>peak[metric]?point:peak);
  const time=Date.parse(selected.at);
  const observed=run.observations?.filter(point=>Date.parse(point.at)>=time && Date.parse(point.at)<time+1000);
  return <>
    <div className="meta"><h2>{series[metric].label} by completion window</h2>
      <label>Latency <select aria-label="Chart metric" value={metric} onChange={event=>setMetric(event.target.value as typeof metric)}>
        {(['p99','p95','p90','p50'] as const).map(key=><option key={key} value={key}>{series[key].label}</option>)}
      </select></label>
    </div>
    <p className="hint">Select a point or a second to inspect the requests behind all three charts.</p>
    <div className="timeline-inspector"><div className="timeline">
      {([metric,'rps','error_percent'] as const).map(key=><Chart key={key} windows={windows} metric={key} selected={selected.at} onSelect={setPicked}/>)}
    </div>
    <div className="window-evidence">
      <label className="field">Measured second<select value={selected.at} onChange={event=>setPicked(event.target.value)}>
        {windows.map(point=><option key={point.at} value={point.at}>{new Date(point.at).toISOString().slice(11,19)} UTC · {point.count} {point.count===1?'request':'requests'}</option>)}
      </select></label>
      <h3>Requests behind this second</h3>
      <p>{selected.count} measured {selected.count===1?'request':'requests'} · {series[metric].label} {ms(selected[metric])} ms · {ms(selected.error_percent)}% request errors</p>
      <p className="hint">{series[metric].label} is measurement {Math.ceil(Number(metric.slice(1))*selected.count/100)} of {selected.count} when sorted fastest to slowest.</p>
      {selected.slowest?.length ? <div className="scroll"><table>
        <caption>Slowest measured requests · {selected.slowest.length} of {selected.count}</caption>
        <thead><tr><th>Operation</th><th>Result</th><th>Duration</th></tr></thead>
        <tbody>{selected.slowest.map((request,index)=><tr key={index}><td>{request.operation}</td>
          <td>{request.status ? `HTTP ${request.status}` : 'Network error'}</td><td>{ms(request.duration_ms)} ms</td></tr>)}</tbody>
      </table></div> : <p className="hint">Individual measurements are available for newly recorded runs.</p>}
      {!!observed?.length && <p>Target observations this second: peak queue {Math.max(...observed.map(point=>point.peak_queue))} · max wait {ms(Math.max(...observed.map(point=>point.max_wait_ms)))} ms</p>}
    </div></div>
  </>;
}

const demos = {
  pool:'Connection pool · saturated', 'pool-fixed':'Connection pool · control',
  memory:'Retained memory · growing', 'memory-fixed':'Retained memory · control',
  nplus:'SQL reads · N+1', 'nplus-fixed':'SQL reads · batched',
  loop:'Event loop · blocked', 'loop-fixed':'Event loop · yielding',
};

function App() {
  const [runs,setRuns] = useState<Run[]>([]);
  const [targets,setTargets] = useState<string[]>([]);
  const [selected,setSelected] = useState('');
  const [run,setRun] = useState<Run>();
  const [online,setOnline] = useState(false);
  const [message,setMessage] = useState('');
  const [scenario,setScenario] = useState<Scenario>();
  const [editor,setEditor] = useState('');
  const [target,setTarget] = useState('demo');
  const [demo,setDemo] = useState('pool');
  const [profile,setProfile] = useState('ramp');
  const [rate,setRate] = useState(35);
  const [seconds,setSeconds] = useState(9);
  const [revision,setRevision] = useState('');
  const [threshold,setThreshold] = useState('');
  const [busy,setBusy] = useState(false);
  const [baseline,setBaseline] = useState('');
  const [comparison,setComparison] = useState<Comparison>();
  const [preview,setPreview] = useState<ReviewPreview>();
  const [provider,setProvider] = useState('ollama');
  const refresh = () => request<Run[]>('/runs').then(setRuns).catch(error => setMessage(errorText(error)));
  useEffect(() => {
    void refresh();
    void request<string[]>('/targets').then(result => {
      setTargets(result);
      if (!result.includes('demo')) { setTarget(result[0] ?? ''); setDemo(''); }
    }).catch(error => setMessage(errorText(error)));
  }, []);

  useEffect(() => {
    setBaseline(''); setComparison(undefined); setPreview(undefined);
    if (!selected) return;
    let active = true;
    let socket:WebSocket | undefined;
    let retry:number | undefined;
    let latest = -1;
    let finished = false;
    const update = (next:Run) => {
      if (!active || next.sequence < latest) return;
      latest = next.sequence;
      finished = terminal(next.state);
      setRun(next);
      if (finished) void refresh();
    };
    const connect = async () => {
      try {
        update(await request<Run>('/runs/' + selected));
        if (!active || finished) return;
        const uri = new URL(api + '/runs/' + selected + '/events', location.href);
        uri.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
        socket = new WebSocket(uri);
        socket.onopen = () => active && setOnline(true);
        socket.onmessage = event => update(JSON.parse(event.data).run);
        socket.onclose = () => {
          if (!active || finished) return;
          setOnline(false);
          retry = window.setTimeout(connect, 1000);
        };
      } catch (error) {
        if (!active) return;
        setMessage(errorText(error));
        retry = window.setTimeout(connect, 1800);
      }
    };
    setOnline(false);
    void connect();
    return () => { active = false; socket?.close(); window.clearTimeout(retry); };
  }, [selected]);

  async function act(work:() => Promise<void>) {
    setMessage(''); setBusy(true);
    try { await work(); } catch (error) { setMessage(errorText(error)); }
    finally { setBusy(false); }
  }

  function start(override?:string) {
    return act(async () => {
      const currentDemo = target === 'demo' ? (override || demo) : '';
      const next = await post<Run>('/runs', {
        target, profile, rate, seconds, revision, seed:1,
        ...(threshold ? { max_p99_ms:Number(threshold) } : {}),
        ...(currentDemo ? { demo:currentDemo } : { scenario:scenario?.id }),
      });
      setRun(next); setSelected(next.id); void refresh();
    });
  }

  return <>
    <header className="topbar"><div><div className="brand">LoadTrace <i>QA</i></div><small>Performance workspace</small></div></header>
    <main>
      <div className="intro"><h1>Trace an API slowdown</h1><p>Run a workload, inspect the evidence, and compare the fix.</p></div>
      <div className="workspace">
        <aside className="stack side">
          <section className="card">
            <h2>Run configuration</h2>
            <form className="form" onSubmit={event => {event.preventDefault(); void start();}}>
              <label className="field">Target<select value={target} onChange={event => {setTarget(event.target.value); setDemo(event.target.value==='demo'?'pool':'');}}>{targets.map(name=><option key={name}>{name}</option>)}</select></label>
              {target==='demo' && <label className="field">Workload<select value={demo} onChange={event=>setDemo(event.target.value)}>
                {Object.entries(demos).map(([key,label])=><option value={key} key={key}>{label}</option>)}
                <option value="">Imported scenario</option>
              </select></label>}
              <label className="field">Profile<select value={profile} onChange={event=>setProfile(event.target.value)}><option value="ramp">Ramp up</option><option value="spike">Spike</option><option value="stress">Stress</option></select></label>
              <div className="split">
                <label className="field">Peak iterations/s<input type="number" min="1" max="100" required value={rate} onChange={event=>setRate(event.target.valueAsNumber)}/></label>
                <label className="field">Duration (s)<input type="number" min="6" max="120" required value={seconds} onChange={event=>setSeconds(event.target.valueAsNumber)}/></label>
              </div>
              <label className="field">p99 threshold (ms)<input type="number" min="0.01" step="any" placeholder="Optional" value={threshold} onChange={event=>setThreshold(event.target.value)}/></label>
              <label className="field">Target revision<input placeholder="Optional commit or build" maxLength={120} value={revision} onChange={event=>setRevision(event.target.value)}/></label>
              <button className="primary" disabled={busy || !targets.length || (!demo && !scenario)}>Start run</button>
            </form>
          </section>
          <section className="card">
            <h2>Import a scenario</h2>
            <label className="field">OpenAPI, Swagger, HAR or Postman
              <input type="file" accept=".json,.yaml,.yml,.har" disabled={busy} onChange={event => {
                const file=event.target.files?.[0];if (!file) return;
                void act(async () => {
                  if (file.size>1048576) throw new Error('Import exceeds 1 MiB.');
                  const imported = await request<Scenario>('/import',{ method:'POST',headers:{'Content-Type':'application/yaml'},body:await file.text() });
                  setScenario(imported);setEditor(JSON.stringify(imported,null,2));setDemo('');
                });
              }}/>
            </label>
            {scenario && <details><summary>{scenario.steps.length} steps · edit scenario</summary>
              <p className="hint">Review request paths, data and headers before reuse.</p>
              <textarea aria-label="Scenario JSON" value={editor} onChange={event=>setEditor(event.target.value)}/>
              <button disabled={busy} onClick={()=>void act(async()=>{ const saved = await post<Scenario>('/scenarios',JSON.parse(editor));setScenario(saved);setEditor(JSON.stringify(saved,null,2));})}>Save version</button>
            </details>}
          </section>
          <section className="card"><h2>Recent runs</h2><div className="history">{runs.length ? runs.map(item=><button
            key={item.id} aria-current={selected===item.id} onClick={()=>{setRun(item);setSelected(item.id);}}>
            {item.config.demo || item.config.target} · {item.state} · {item.id.slice(0,7)}
          </button>) : <small>No runs yet</small>}</div></section>
        </aside>
        <section className="stack" aria-label="Run results">
          {message && <div className="card error" role="alert">{message}</div>}
          {!run ? <div className="card empty"><h2>Ready to measure</h2><p>Start the connection pool workload to see how queueing affects p99.</p></div> : <>
            <section className="card">
              <div className="meta"><h2>{run.config.demo ? demos[run.config.demo as keyof typeof demos] : run.config.target}</h2><span className={'status'+(run.state==='failed' || run.sla==='fail'?' warn':'')}>{run.state}</span></div>
              <small>{run.id.slice(0,8)} · {run.config.profile} · {run.config.rate} scheduled iterations/s{terminal(run.state) ? '' : online ? ' · live' : ' · connecting'}</small>
              {run.error && <p className="error">{run.error}</p>}
              <div className="metrics">
                {([['p50',run.overall.p50,'ms'],['p90',run.overall.p90,'ms'],['p95',run.overall.p95,'ms'],['p99',run.overall.p99,'ms'],['Throughput',run.overall.rps,'req/s'],['Errors',run.overall.error_percent,'%'],['Completed',run.overall.count,''],['Dropped iterations',run.overall.dropped,'']] as const).map(([label,value,unit])=><div key={label} className="metric"><span>{label}</span><strong>{run.overall.count || label==='Dropped iterations' ? ms(value)+' '+unit : '—'}</strong></div>)}
              </div>
              <RunTimeline key={run.id} run={run}/>
              <div className="row">
                {terminal(run.state) ? ['html','pdf','md'].map(format=><a key={format} className="button" href={api+'/runs/'+run.id+'/report/'+format+(baseline?'?baseline='+baseline:'')}>{format.toUpperCase()} report</a>) :
                  <button disabled={busy} onClick={()=>void act(async()=>{await post('/runs/'+run.id+'/cancel',{});})}>Cancel</button>}
                {run.sla!=='not_evaluated' && <span className={'status'+(run.sla==='fail'?' warn':'')}>SLA {run.sla}</span>}
              </div>
              {terminal(run.state) && <div className="comparison">
                <label className="field">Compare with baseline<select value={baseline} onChange={event=>{
                  const id=event.target.value;setBaseline(id);setComparison(undefined);
                  if (id) void act(async()=>setComparison(await request<Comparison>('/runs/'+run.id+'/compare?baseline='+id)));
                }}><option value="">Select a completed run</option>{runs.filter(item=>item.id!==run.id&&item.state==='completed').map(item=><option value={item.id} key={item.id}>{item.config.demo || item.config.target} · {item.id.slice(0,8)}</option>)}</select></label>
                {comparison && <div className="measure">{comparison.comparable ? `p99 change: ${ms(comparison.p99_delta_ms)} ms${comparison.p99_delta_percent===null?'':` (${ms(comparison.p99_delta_percent)}%)`}` : comparison.reason}</div>}
              </div>}
            </section>
            <section className="card">
              <h2>Diagnosis</h2>
              {run.findings?.map(finding=><article className="finding" key={finding.title}>
                <h3>{finding.title}</h3>
                {finding.explanation && <p>{finding.explanation}</p>}
                {finding.evidence?.length ? <p><small>Evidence {finding.evidence.join(', ')}</small></p> : null}
                {finding.alternative && <p><small>Alternative · {finding.alternative}</small></p>}
                <p><small>Verify · {finding.check}</small></p>
              </article>)}
              {!run.findings?.length && <p className="hint">Collecting evidence.</p>}
              {!!run.observations?.length && <details><summary>Target observations</summary>
                <div className="scroll"><table><thead><tr>{['ID','UTC','Pool','Queue peak','Wait ms','SQL/request','Retained B','Loop lag ms'].map(label=><th key={label}>{label}</th>)}</tr></thead><tbody>
                  {run.observations.map(o=><tr key={o.id}><td>{o.id}</td><td>{o.at.slice(11,23)}</td><td>{o.pool_in_use}/{o.pool_limit}</td><td>{o.peak_queue}</td><td>{ms(o.max_wait_ms)}</td><td>{o.sql_per_request}</td><td>{o.retained_bytes}</td><td>{ms(o.lag_ms)}</td></tr>)}
                </tbody></table></div>
              </details>}
              {terminal(run.state) && !!run.observations?.length && <details><summary>Optional AI review</summary>
                <p className="hint">Review the numerical evidence and choose which configured provider receives it.</p>
                {!preview && <button disabled={busy} onClick={()=>void act(async()=>setPreview(await request('/runs/'+run.id+'/review')))}>Preview data</button>}
                {preview && <><pre className="scroll">{JSON.stringify(preview,null,2)}</pre><div className="row">
                  <select aria-label="AI provider" value={provider} onChange={event=>setProvider(event.target.value)}><option value="ollama">Ollama</option><option value="openai">OpenAI</option><option value="claude">Claude</option></select>
                  <button disabled={busy} onClick={()=>void act(async()=>setRun(await post('/runs/'+run.id+'/review',{provider,confirm:true})))}>Send evidence for review</button>
                </div></>}
                {run.ai_review && <p>{run.ai_review}</p>}
              </details>}
            </section>
            {run.operations && <section className="card"><h2>HTTP operations</h2><table><thead><tr><th>Operation</th><th>Requests</th><th>p99 (ms)</th><th>4xx</th><th>5xx</th><th>Network</th></tr></thead><tbody>{Object.entries(run.operations).map(([name,value])=>
              <tr key={name}><td>{name}</td><td>{value.count}</td><td>{ms(value.p99)}</td><td>{value.http_4xx}</td><td>{value.http_5xx}</td><td>{value.network}</td></tr>)}</tbody></table></section>}
          </>}
        </section>
      </div>
    </main>
  </>;
}

createRoot(document.getElementById('root')!).render(<App/>);
