import { createServer } from 'node:http';
import { DatabaseSync } from 'node:sqlite';
import { performance, monitorEventLoopDelay } from 'node:perf_hooks';
import { setTimeout as delay } from 'node:timers/promises';
import { readFileSync } from 'node:fs';

const db = new DatabaseSync(':memory:');
db.exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY);
  CREATE TABLE positions (order_id INTEGER, sku TEXT);
  WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<32)
  INSERT INTO orders SELECT i FROM n;
  INSERT INTO positions SELECT id, 'part-' || id FROM orders;`);
const orders = db.prepare('SELECT id FROM orders ORDER BY id');
const positions = db.prepare('SELECT sku FROM positions WHERE order_id = ?');
const combined = db.prepare('SELECT order_id AS id, sku FROM positions ORDER BY order_id');
const lag = monitorEventLoopDelay({ resolution: 5 });
lag.enable();
const retained = [];
const pool = { active: 0, limit: 0, waiting: [], peakQueue: 0, peakWait: 0 };
let sqlCount = 0;
let synchronousWorkMS = 0;
const limit = 48;

async function transaction(fixed) {
  const capacity = fixed ? 12 : 2;
  pool.limit = capacity;
  const started = performance.now();
  if (pool.active >= capacity) {
    if (pool.waiting.length >= limit) return null;
    await new Promise(resolve => {
      pool.waiting.push(resolve);
      pool.peakQueue = Math.max(pool.waiting.length, pool.peakQueue);
    });
  } else {
    pool.active++;
  }
  pool.peakWait = Math.max(pool.peakWait, performance.now() - started);
  try {
    await delay(120);
    return combined.get();
  } finally {
    const next = pool.waiting.shift();
    if (next) next();
    else pool.active--;
  }
}

function network() {
  try {
    const lines = readFileSync('/proc/net/dev', 'utf8').trim().split('\n').slice(2);
    const interfaces = lines.map(line => line.split(':')[1].trim().split(/\s+/).map(Number));
    return {
      rx_bytes: interfaces.reduce((sum, counters) => sum + counters[0], 0),
      tx_bytes: interfaces.reduce((sum, counters) => sum + counters[8], 0),
    };
  } catch {
    return {};
  }
}

function reply(res, status, value) {
  res.writeHead(status, { 'Content-Type': 'application/json' });
  res.end(value === undefined ? undefined : JSON.stringify(value));
}

const server = createServer(async (req, res) => {
  try {
    const path = req.url.split('?')[0];
    if (req.method === 'POST' && path === '/reset') {
      if (pool.active > 0) return reply(res, 409);
      retained.length = 0;
      sqlCount = 0;
      synchronousWorkMS = 0;
      pool.limit = pool.peakQueue = pool.peakWait = 0;
      lag.reset();
      return reply(res, 204);
    }
    if (req.method !== 'GET') return reply(res, 405);
    if (path === '/health') return reply(res, 200, { ok: true });
    if (path === '/observe') {
      const cpu = process.cpuUsage();
      return reply(res, 200, {
        at: new Date().toISOString(),
        pool_in_use: pool.active,
        pool_limit: pool.limit,
        peak_queue: pool.peakQueue,
        max_wait_ms: pool.peakWait,
        sql_per_request: sqlCount,
        retained_bytes: retained.length * 65536,
        lag_ms: lag.max / 1e6,
        synchronous_work_ms: synchronousWorkMS,
        rss_bytes: process.memoryUsage.rss(),
        cpu_seconds: (cpu.user + cpu.system) / 1e6,
        ...network(),
      });
    }
    switch (path) {
      case '/work/pool':
      case '/work/pool-fixed': {
        const row = await transaction(path.endsWith('-fixed'));
        return reply(res, row ? 200 : 503, row || { status: 'queue full' });
      }
      case '/work/nplus': {
        const rows = orders.all().map(({ id }) => ({ id, sku: positions.get(id).sku }));
        sqlCount = rows.length + 1;
        return reply(res, 200, rows);
      }
      case '/work/nplus-fixed':
        sqlCount = 1;
        return reply(res, 200, combined.all());
      case '/work/memory':
        if (retained.length < 384) retained.push(Buffer.alloc(65536, 1));
        return reply(res, 200, { ok: true });
      case '/work/memory-fixed':
        Buffer.alloc(65536, 1);
        return reply(res, 200, { ok: true });
      case '/work/loop': {
        const start = performance.now();
        const deadline = start + 28;
        while (performance.now() < deadline) { /* simulate synchronous computation */ }
        synchronousWorkMS = Math.max(synchronousWorkMS, performance.now() - start);
        return reply(res, 200, { ok: true });
      }
      case '/work/loop-fixed':
        await delay(28);
        return reply(res, 200, { ok: true });
      default:
        return reply(res, 404, { error: 'unknown demo route' });
    }
  } catch {
    reply(res, 500, { error: 'demo request failed' });
  }
});
server.maxConnections = 160;
server.requestTimeout = 4000;
server.listen(Number(process.env.DEMO_PORT || 8081), process.env.DEMO_BIND || '127.0.0.1');
