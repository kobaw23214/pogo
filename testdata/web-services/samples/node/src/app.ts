import { createHash } from 'node:crypto';
import express, { type Express } from 'express';
import { NoteStore } from './store.js';
import { page } from './page.js';

/** What /api/info reports. The acceptance scripts change this line to make a second version. */
export const VERSION = '1';

/** Reports whether the secret arrived without revealing it. */
function secretDigest(value: string | undefined) {
  if (!value) return { set: false };
  return { set: true, sha256: createHash('sha256').update(value).digest('hex') };
}

export function createApp(directory: string): Express {
  const app = express();
  const store = new NoteStore(directory);
  app.use(express.json({ limit: '64kb' }));

  app.get('/health', (_req, res) => { res.json({ status: 'ok' }); });

  app.get('/api/info', (_req, res) => {
    res.json({
      app: 'sample-node', language: 'node', version: VERSION,
      mode: process.env.APP_MODE ?? '', secret: secretDigest(process.env.API_TOKEN),
    });
  });

  // Calls another endpoint of this same service over 127.0.0.1.
  app.get('/api/self', async (req, res) => {
    try {
      const answer = await fetch(`http://127.0.0.1:${req.socket.localPort}/api/info`, { signal: AbortSignal.timeout(3000) });
      const info = await answer.json() as { version: string };
      res.json({ ok: answer.ok, version: info.version });
    } catch (error) {
      res.status(502).json({ ok: false, error: String((error as Error).cause ?? error) });
    }
  });

  app.get('/api/notes', async (_req, res) => { res.json({ notes: await store.list() }); });

  app.post('/api/notes', async (req, res) => {
    const text = typeof req.body?.text === 'string' ? req.body.text.trim() : '';
    if (!text) { res.status(400).json({ error: 'text is required' }); return; }
    res.status(201).json(await store.add(text));
  });

  app.get('/', (_req, res) => { res.type('html').send(page); });
  return app;
}
