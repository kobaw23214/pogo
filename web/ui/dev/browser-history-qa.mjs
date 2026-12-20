import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import { chromium } from '../../../browser-runtime/node_modules/playwright/index.mjs';

const base = process.argv[2] || 'http://127.0.0.1:19805';
const output = process.argv[3] || '/tmp/pogo-browser-history-ui';
assert.ok(['127.0.0.1', 'localhost'].includes(new URL(base).hostname));
await fs.mkdir(output, { recursive: true });
const browser = await chromium.launch({ headless: true });
const checks = [];
const check = (name, condition) => { assert.ok(condition, name); checks.push(name); console.log('PASS', name); };
try {
  // Native toolbar component contract with synthetic state only. Real
  // Chromium A→B→Back is independently exercised by runtime/history.test.js.
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.route(url => url.pathname.startsWith('/api/'), route => route.abort());
  await page.goto(base + '/dev/browser-sheets.html');
  await page.waitForFunction(() => window.__sheetsFixture);
  await page.evaluate(() => window.__sheetsFixture.patchState({ url: 'about:blank', title: 'Blank fixture', can_go_back: false, page_loading: false }));
  const pane = page.locator('.native-browser:visible');
  const back = pane.getByTestId('browser-back');
  await back.waitFor();
  check('native Back precedes Reload', await back.evaluate(button => button.nextElementSibling?.querySelector('path')?.getAttribute('d') === 'M16 6.5a6.5 6.5 0 1 0 .3 6M16 2.5v4.5h-4.5'));
  check('native observing a page never grants history navigation', await back.isDisabled());
  await page.screenshot({ path: `${output}/native.png` });
  check('native no browser exception', errors.length === 0);
  await fs.writeFile(`${output}/summary.json`, JSON.stringify({ passed: true, scope: 'Native toolbar ordering and disabled states only. Real traversal independently tested in Chromium worker.', checks }, null, 2));
} finally { await browser.close(); }
