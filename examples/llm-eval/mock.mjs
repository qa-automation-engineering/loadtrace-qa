import { createServer } from 'node:http';
import { setTimeout as sleep } from 'node:timers/promises';

const variant = process.argv[2] || 'good';
const port = Number(process.argv[3] || 18761);
const variants = new Set(['good','alternate','balanced-base','balanced-regression','slow','expensive','no-usage','broken','limited']);
if (!variants.has(variant)) throw new Error('unknown fixture variant');
const base = {
  'invoice.amount': '{"amount":1200}',
  'invoice.currency': '{"currency":"RUB"}',
  'order.count': '{"quantity":2}',
  'order.state': '{"state":"paid"}',
  'ticket.route': 'billing',
};
if (variant === 'alternate') base['order.state'] = '{"state":"settled"}';
if (variant === 'balanced-base') base['invoice.amount'] = '{"amount":1199}';
if (variant === 'balanced-regression') base['invoice.currency'] = '{"currency":"USD"}';

const server = createServer(async (req, res) => {
  if (req.method !== 'POST' || req.url !== '/v1/chat/completions') {
    res.writeHead(404).end();
    return;
  }
  try {
    let raw = '';
    for await (const chunk of req) {
      raw += chunk;
      if (raw.length > 8192) { res.writeHead(413).end(); return; }
    }
    const input = JSON.parse(raw);
    const key = Object.keys(base).find(k => input.messages[0].content.includes(k));
    if (!key) { res.writeHead(400).end(); return; }
    if (variant === 'limited' && key === 'order.count') { res.writeHead(429).end(); return; }
    const response = base[key];
    const usage = variant === 'expensive' ?
      {prompt_tokens:35, completion_tokens:65, total_tokens:100} :
      {prompt_tokens:15, completion_tokens:5, total_tokens:20};
    const metrics = variant === 'no-usage' ? {} : {usage};
    if (!input.stream) {
      res.writeHead(200, {'Content-Type':'application/json'}).end(JSON.stringify({
        choices:[{message:{content:response}, finish_reason:'stop'}], ...metrics
      }));
      return;
    }
    res.writeHead(200, {'Content-Type':'text/event-stream'});
    const send = payload => res.write('data: ' + JSON.stringify(payload) + '\n\n');
    send({choices:[{delta:{role:'assistant'}}]});
    await sleep(variant === 'slow' ? 230 : 18);
    send({choices:[{delta:{content:response.slice(0,4)}}]});
    await sleep(22);
    send({choices:[{delta:{content:response.slice(4)},finish_reason:'stop'}]});
    if (variant === 'broken' && key === 'order.count') { res.end(); return; }
    send({choices:[],...metrics});
    res.end('data: [DONE]\n\n');
  } catch {
    if (!res.headersSent) res.writeHead(400);
    res.end();
  }
});
server.listen(port, '127.0.0.1', () => {
  console.log(server.address().port);
});
