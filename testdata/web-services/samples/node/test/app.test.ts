import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, before, test } from 'node:test';
import type { Server } from 'node:http';
import { createApp } from '../src/app.js';
import { NoteStore, type Note } from '../src/store.js';

let server: Server;
let base = '';

before(async () => {
  const app = createApp(await mkdtemp(join(tmpdir(), 'notes-')));
  await new Promise<void>(resolve => { server = app.listen(0, '127.0.0.1', () => resolve()); });
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

after(() => { server.close(); server.closeAllConnections(); });

const post = (body: unknown) => fetch(`${base}/api/notes`, {
  method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
});

test('health', async () => {
  assert.equal((await fetch(`${base}/health`)).status, 200);
});

test('notes are kept', async () => {
  assert.equal((await post({ text: ' 买牛奶 ' })).status, 201);
  const { notes } = await (await fetch(`${base}/api/notes`)).json() as { notes: Note[] };
  assert.deepEqual(notes.map(note => note.text), ['买牛奶']);
});

test('an empty note is refused', async () => {
  assert.equal((await post({ text: '  ' })).status, 400);
});

test('two notes added at once are both kept', async () => {
  const store = new NoteStore(await mkdtemp(join(tmpdir(), 'notes-')));
  await Promise.all([store.add('一'), store.add('二')]);
  assert.equal((await store.list()).length, 2);
});

test('reaches itself over loopback', async () => {
  const answer = await fetch(`${base}/api/self`);
  assert.equal(answer.status, 200);
  assert.equal((await answer.json() as { ok: boolean }).ok, true);
});
