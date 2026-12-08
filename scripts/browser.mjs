import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { chromium } from 'playwright-core';

const output = process.env.BROWSER_OUTPUT || 'test-output/browser';
await mkdir(output, { recursive:true });
const bundledLinuxBrowser = process.platform==='linux' && process.arch==='x64' && !process.env.CHROMIUM;
const executablePath = process.env.CHROMIUM || (bundledLinuxBrowser ?
  await (await import('@sparticuz/chromium')).default.executablePath() : undefined);
const browser = await chromium.launch({ executablePath, headless:true });
const page = await browser.newPage({ viewport:{width:1360,height:940}, reducedMotion:'reduce' });
const errors=[];
page.on('pageerror',error=>errors.push(error.message));
const root=process.env.LOADTRACE_URL || 'http://127.0.0.1:8080';
let connections=0;
await page.routeWebSocket(/\/events$/, async socket=>{
  if (++connections===1) {
    await socket.close({code:1012,reason:'test reconnect'});
    return;
  }
  socket.connectToServer();
});
let frame=0;
const screenshot=()=>page.screenshot({path:`${output}/frame-${String(++frame).padStart(3,'0')}.png`});
try {
  await page.goto(root);
  const start=page.getByRole('button',{name:'Start run'});
  await page.getByRole('option',{name:'demo',exact:true}).waitFor({state:'attached'});
  await screenshot();
  await start.click();
  await page.getByRole('heading',{name:'p99 by completion window'}).waitFor();
  await screenshot();
  const runText=page.locator('.meta .status');
  for(let i=0;i<11 && await runText.textContent()!=='completed';i++){
    await page.waitForTimeout(1000);
    await screenshot();
  }
  await page.getByRole('heading',{name:'Connection pool saturation'}).waitFor({timeout:15000});
  await page.getByRole('link',{name:'HTML report'}).waitFor();
  const download=page.waitForEvent('download');
  await page.getByRole('link',{name:'HTML report'}).click();
  await (await download).saveAs(output+'/browser-report.html');
  const links=await page.getByRole('link',{name:'HTML report'}).getAttribute('href');
  const id=links.split('/')[4];
  assert.ok(id);
  const response=await page.request.get(root+'/api/v1/runs/'+id);
  const run=await response.json();
  assert.equal(run.state,'completed');
  assert.ok(connections>=2,'WebSocket did not reconnect');
  assert.ok(run.overall.count>10);
  assert.ok((await page.locator('.metric strong').nth(3).textContent()).includes(run.overall.p99.toLocaleString('en',{maximumFractionDigits:2})));
  const measured=run.windows.find(point=>point.slowest?.length);
  assert.ok(measured,'missing measured requests for a completion window');
  const chart=page.getByRole('group',{name:'p99 by one-second completion window'});
  await chart.getByRole('button',{name:new RegExp(measured.at)}).click();
  assert.equal(await page.getByLabel('Measured second').inputValue(),measured.at);
  assert.equal(await page.locator('.timeline [aria-pressed=true]').count(),3);
  assert.equal(await page.getByRole('table',{name:/Slowest measured requests/}).locator('tbody tr').count(),measured.slowest.length);
  assert.ok((await page.getByRole('table',{name:/Slowest measured requests/}).locator('tbody tr').first().textContent()).includes(measured.slowest[0].duration_ms.toLocaleString('en',{maximumFractionDigits:2})));
  const peak=run.windows.reduce((max, point)=>point.p99>max.p99?point:max);
  await chart.getByRole('button',{name:new RegExp(peak.at)}).click();
  await page.locator('.intro').click();
  await page.screenshot({path:output+'/dashboard.png',fullPage:true});
  for (const [label,filename] of [['PDF report','browser-report.pdf'],['MD report','browser-report.md']]){
    const file=page.waitForEvent('download');
    await page.getByRole('link',{name:label}).click();
    await (await file).saveAs(output+'/'+filename);
  }
  await screenshot();
  await page.reload();
  await page.getByRole('button',{name:new RegExp(id.slice(0,7))}).click();
  await page.getByRole('heading',{name:'Connection pool saturation'}).waitFor();
  assert.deepEqual(errors,[]);
  console.log(`Browser run ${id}: live result, reconnect, measured p99, HTML download and reopened history verified.`);
} finally {
  await browser.close();
}
