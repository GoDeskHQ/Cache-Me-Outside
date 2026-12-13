// Recipe: durable agent memory with the Cache Me Outside Node SDK.
//   CMO_URL=https://cache.example.com CMO_TOKEN=cmo_tok_... node examples/agent-memory.js
'use strict';
const { Client, APIError } = require('../api.js');

(async () => {
  const c = new Client(process.env.CMO_URL, process.env.CMO_TOKEN);
  try { await c.createBank('demo-agent', 30); } catch (e) { if (!(e instanceof APIError) || e.status !== 409) throw e; }
  await c.remember('demo-agent', { kind: 'decision', key: 'db.engine', content: 'Use Postgres for the control plane' });
  const cp = await c.checkpoint('demo-agent', 'after-db-decision');
  for (const m of await c.recall('demo-agent', 'postgres', { limit: 5 })) console.log(m.id, m.kind, m.content);
  console.log('brief counts:', (await c.brief('demo-agent')).counts, 'checkpoint:', cp);
  // Redis/Valkey: pass the connect URL to parseUrl()/glideOptions() from index.js.
  const [inst] = await c.instances();
  if (inst) console.log('connect with:', (await c.connect(inst.id)).connection_string);
})().catch((e) => { console.error(e.message); process.exit(1); });
