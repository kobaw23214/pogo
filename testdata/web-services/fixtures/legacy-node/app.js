// A node-web site as the platform has always run them: standard library, no build
// step. It follows the sample protocol and reports its process start time (A11).
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { randomUUID } = require('node:crypto');

const VERSION = '1';
const STARTED = Date.now() / 1000;
const DATA = path.join(process.env.POGO_DATA_DIR || 'data', 'notes.json');

function load() {
  try { return JSON.parse(fs.readFileSync(DATA, 'utf8')); } catch (error) { if (error.code === 'ENOENT') return []; throw error; }
}

const server = http.createServer((request, response) => {
  const reply = (value, status = 200, kind = 'application/json') => {
    const data = Buffer.from(typeof value === 'string' ? value : JSON.stringify(value));
    response.writeHead(status, { 'Content-Type': kind, 'Content-Length': data.length });
    response.end(data);
  };
  const url = request.url.split('?')[0];
  if (request.method === 'GET' && url === '/health') return reply({ status: 'ok' });
  if (request.method === 'GET' && url === '/api/info') return reply({ app: 'legacy-node', language: 'node', version: VERSION, started: STARTED });
  if (request.method === 'GET' && url === '/api/notes') return reply({ notes: load() });
  if (request.method === 'GET' && url === '/') return reply('<!doctype html><meta charset=utf-8><title>便签</title><h1>便签（老式 Node）</h1>', 200, 'text/html; charset=utf-8');
  if (request.method === 'POST' && url === '/api/notes') {
    const chunks = [];
    request.on('data', chunk => chunks.push(chunk));
    request.on('end', () => {
      let text = '';
      try { text = String(JSON.parse(Buffer.concat(chunks).toString()).text || '').trim(); } catch { /* refused below */ }
      if (!text) return reply({ error: 'text is required' }, 400);
      const note = { id: randomUUID(), text, at: Date.now() / 1000 };
      fs.writeFileSync(`${DATA}.next`, JSON.stringify([...load(), note]));
      fs.renameSync(`${DATA}.next`, DATA);
      return reply(note, 201);
    });
    return undefined;
  }
  return reply({ error: 'not found' }, 404);
});

server.listen(Number(process.env.PORT || 8080), process.env.HOST || '0.0.0.0', () => console.log(`legacy-node ${VERSION} listening`));
