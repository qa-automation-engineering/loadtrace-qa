import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { setTimeout as sleep } from 'node:timers/promises';
import { spawn } from 'node:child_process';

const secret = 'fixture-bearer-canary-12345';
const ids = new Set();
let sequence = 0;
const fixture = createServer((request,response) => {
  response.setHeader('content-type','application/json');
  if(request.headers.authorization!== 'Bearer '+secret){
    response.writeHead(401).end('{}');
    return;
  }
  if(request.method==='POST' && request.url==='/orders'){
    const id='test '+(++sequence);
    ids.add(id);
    response.writeHead(201).end(JSON.stringify({data:{id}}));
    return;
  }
  const match=/^\/orders\/([^?]+)\?tenant=qa%20lab$/.exec(request.url);
  if (request.method==='GET' && match && ids.delete(decodeURIComponent(match[1]))){
    response.writeHead(200).end('{"ok":true}');
    return;
  }
  response.writeHead(404).end('{}');
});
fixture.listen(0,'127.0.0.1');
await once(fixture,'listening');
const server = spawn(process.env.LOADTRACE_BIN || './bin/loadtrace',['serve'],{
  env:{...process.env,
    LOADTRACE_DB:':memory:',
    LOADTRACE_BIND:'127.0.0.1:18080',
    LOADTRACE_TARGETS:JSON.stringify({
      fixture:{origin:'http://127.0.0.1:'+fixture.address().port,bearer_env:'FIXTURE_TOKEN',variables:{tenant:'qa lab'}},
      unavailable:{origin:'http://127.0.0.1:1'},
    }),
    FIXTURE_TOKEN:secret,
  },
  stdio:['ignore','inherit','inherit'],
});
const exited=once(server,'exit');
const root='http://127.0.0.1:18080';
async function request(path,method='GET',body){
  const response=await fetch(root+'/api/v1'+path,{method,headers:{'content-type':'application/json'},body:body&&JSON.stringify(body)});
  assert.ok(response.ok, `HTTP ${response.status} ${await response.clone().text()}`);
  const text=await response.text();
  assert.ok(!text.includes(secret));
  return JSON.parse(text);
}
async function completed(run){
  for(let i=0;i<80;i++){
    const result=await request('/runs/'+run.id);
    if(!['queued','running'].includes(result.state))return result;
    await sleep(250);
  }
  throw new Error('test run timeout');
}
try{
  let ready=false;
  for(let i=0;i<40;i++){
    try {if((await fetch(root+'/health')).ok){ready=true;break;}}catch{}
    await sleep(150);
  }
  assert.ok(ready);
  const openapi=await request('/import','POST',{
    openapi:'3.1.0',
    paths:{'/orders':{post:{requestBody:{content:{'application/json':{example:{product:'notebook'}}}}}}},
  });
  const journey=await request('/scenarios','POST',{steps:[
    {...openapi.steps[0],capture:{order_id:'data.id'}},
    {method:'GET',path:'/orders/{{order_id}}',query:{tenant:'{{tenant}}'}},
  ]});
  const config={target:'fixture',scenario:journey.id,profile:'spike',seconds:6,rate:5,max_error_percent:0};
  const result=await completed(await request('/runs','POST',config));
  assert.equal(result.state,'completed',result.error);
  assert.equal(result.sla,'pass');
  assert.equal(result.operations['step-1'].count,result.operations['step-2'].count);
  assert.ok(result.operations['step-2'].count>5);
  assert.equal(ids.size,0);
  for(const format of ['md','html','pdf']){
    const response=await fetch(root+'/api/v1/runs/'+result.id+'/report/'+format);
    assert.ok(response.ok);
    assert.ok(!(await response.text()).includes(secret));
  }
  const unavailable=await completed(await request('/runs','POST',{...config,target:'unavailable'}));
  assert.equal(unavailable.state,'failed');
  const denied=await fetch(root+'/api/v1/runs',{method:'POST',headers:{origin:'http://untrusted.example','content-type':'application/json'},body:JSON.stringify(config)});
  assert.equal(denied.status,403);
  const invalid=await fetch(root+'/api/v1/runs',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({...config,target:'other'})});
  assert.equal(invalid.status,400);
  console.log('Import → captured response ID → authenticated encoded follow-up, unavailable target and secret canary verified.');
} finally {
  fixture.close();
  server.kill();
  await exited;
}
