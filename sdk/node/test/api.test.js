'use strict';
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const { Client, APIError } = require('../api.js');

const routes = {
  'POST /api/memory/banks': [201, { name: 'proj' }],
  'POST /api/memory/banks/proj/memories': [201, { memory: { id: 'm2' }, superseded: 'm1', duplicate: false }],
  'GET /api/memory/banks/proj/memories': [200, { memories: [{ id: 'm2', score: 2 }] }],
  'GET /api/memory/banks/proj/brief': [200, { counts: { decision: 1 } }],
  'DELETE /api/memory/banks/proj/memories/m2': [204, null],
  'POST /api/memory/banks/proj/checkpoints': [201, { id: 'c1' }],
  'POST /api/memory/banks/proj/checkpoints/c1/restore': [200, { restored: 2, retired: 1 }],
  'POST /api/instances/i1/snapshots': [202, { id: 's1', status: 'requested' }],
};

test('memory flow and errors', async () => {
  const seen = [];
  const srv = http.createServer((req, res) => {
    let data = '';
    req.on('data', (c) => { data += c; });
    req.on('end', () => {
      seen.push([req.method, req.url, data ? JSON.parse(data) : null]);
      let [code, out] = routes[req.method + ' ' + req.url.split('?')[0]] || [404, { error: 'not found' }];
      if (req.headers.authorization !== 'Bearer tok') [code, out] = [401, { error: 'authentication required' }];
      res.writeHead(code);
      res.end(out === null ? '' : JSON.stringify(out));
    });
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  const base = 'http://127.0.0.1:' + srv.address().port + '/';
  try {
    const c = new Client(base, 'tok');
    await c.createBank('proj', 30);
    assert.strictEqual((await c.remember('proj', { kind: 'decision', content: 'Postgres', key: 'db' })).superseded, 'm1');
    assert.deepStrictEqual(seen.at(-1)[2], { kind: 'decision', content: 'Postgres', key: 'db' });
    assert.strictEqual((await c.recall('proj', 'postgres', { kind: 'decision', asOf: 10, limit: 5 }))[0].score, 2);
    assert.strictEqual(seen.at(-1)[1], '/api/memory/banks/proj/memories?as_of=10&kind=decision&limit=5&q=postgres');
    assert.strictEqual((await c.brief('proj', 's1')).counts.decision, 1);
    await c.forget('proj', 'm2');
    assert.strictEqual(await c.checkpoint('proj', 'before'), 'c1');
    assert.deepStrictEqual(await c.restore('proj', 'c1'), { restored: 2, retired: 1 });
    assert.strictEqual((await c.requestSnapshot('i1')).status, 'requested');
    await assert.rejects(new Client(base, 'bad').instances(), (e) => e instanceof APIError && e.status === 401 && e.apiMessage === 'authentication required');
    await assert.rejects(c.instances(), (e) => e instanceof APIError && e.status === 404);
  } finally {
    srv.close();
  }
});
