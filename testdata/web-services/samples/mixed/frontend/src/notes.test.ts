import assert from 'node:assert/strict';
import { test } from 'node:test';
import { arrange, summary, type Note } from './notes.ts';

const note = (text: string, at: string): Note => ({ id: at, text, at });

test('newest first, empty ones left out', () => {
  const notes = [note('旧', '2026-01-01'), note(' ', '2026-03-01'), note('新', '2026-02-01')];
  assert.deepEqual(arrange(notes).map(n => n.text), ['新', '旧']);
});

test('summary', () => {
  assert.equal(summary([]), '还没有便签');
  assert.equal(summary([note('一', '2026-01-01')]), '共 1 条');
});
