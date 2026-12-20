import { createApp, VERSION } from './app.js';

const host = process.env.HOST ?? '127.0.0.1';
const port = Number(process.env.PORT ?? '8080');
const server = createApp(process.env.POGO_DATA_DIR ?? 'data').listen(port, host, () => {
  console.log(`sample-node ${VERSION} listening on ${host}:${port}`);
});
for (const signal of ['SIGTERM', 'SIGINT'] as const) {
  process.on(signal, () => { server.close(() => process.exit(0)); server.closeAllConnections(); });
}
