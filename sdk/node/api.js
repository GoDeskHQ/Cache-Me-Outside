// Cache Me Outside control-plane client (fetch-based, Node 18+).
'use strict';

class APIError extends Error {
  constructor(status, message) {
    super('cmod: ' + status + ' ' + message);
    this.status = status;
    this.apiMessage = message;
  }
}

const q = encodeURIComponent;

class Client {
  constructor(baseUrl, token, { fetchImpl = globalThis.fetch } = {}) {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
    this.token = token;
    this.fetch = fetchImpl;
  }

  async _do(method, path, body) {
    const headers = { Authorization: 'Bearer ' + this.token, Accept: 'application/json' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const r = await this.fetch(this.baseUrl + path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await r.text();
    if (!r.ok) {
      let msg = '';
      try { msg = JSON.parse(text).error || ''; } catch { /* not json */ }
      throw new APIError(r.status, msg);
    }
    return text ? JSON.parse(text) : null;
  }

  async instances() { return (await this._do('GET', '/api/instances')).instances; }
  createInstance(name, memoryMb) { return this._do('POST', '/api/instances', memoryMb ? { name, memory_mb: memoryMb } : { name }); }
  connect(id, user) { return this._do('GET', '/api/instances/' + q(id) + '/connect' + (user ? '?user=' + q(user) : '')); }
  requestSnapshot(id) { return this._do('POST', '/api/instances/' + q(id) + '/snapshots'); }
  async snapshots(id) { return (await this._do('GET', '/api/instances/' + q(id) + '/snapshots')).snapshots; }

  createBank(name, retentionDays = 0) { return this._do('POST', '/api/memory/banks', { name, retention_days: retentionDays }); }
  remember(bank, { kind, content, key, tags, session, ttlSeconds, ifMatch }) {
    const body = { kind, content };
    if (key) body.key = key;
    if (tags && tags.length) body.tags = tags;
    if (session) body.session = session;
    if (ttlSeconds) body.ttl_seconds = ttlSeconds;
    if (ifMatch) body.if_match = ifMatch;
    return this._do('POST', '/api/memory/banks/' + q(bank) + '/memories', body);
  }
  async recall(bank, query = '', { kind, tag, session, asOf, limit } = {}) {
    const p = new URLSearchParams();
    for (const [k, v] of [['as_of', asOf], ['kind', kind], ['limit', limit], ['q', query], ['session', session], ['tag', tag]]) {
      if (v) p.set(k, String(v));
    }
    return (await this._do('GET', '/api/memory/banks/' + q(bank) + '/memories?' + p.toString())).memories;
  }
  brief(bank, session) { return this._do('GET', '/api/memory/banks/' + q(bank) + '/brief' + (session ? '?session=' + q(session) : '')); }
  async forget(bank, id) { await this._do('DELETE', '/api/memory/banks/' + q(bank) + '/memories/' + q(id)); }
  async checkpoint(bank, name) { return (await this._do('POST', '/api/memory/banks/' + q(bank) + '/checkpoints', { name })).id; }
  restore(bank, cid) { return this._do('POST', '/api/memory/banks/' + q(bank) + '/checkpoints/' + q(cid) + '/restore'); }
}

module.exports = { Client, APIError };
