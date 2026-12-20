import { randomUUID } from 'node:crypto';
import { mkdir, readFile, rename, writeFile } from 'node:fs/promises';
import { join } from 'node:path';

export interface Note { id: string; text: string; at: string }

/** Keeps the notes in one JSON file, so data survives a restart and a change of version. */
export class NoteStore {
  private readonly file: string;
  private queue: Promise<unknown> = Promise.resolve();

  constructor(private readonly directory: string) {
    this.file = join(directory, 'notes.json');
  }

  async list(): Promise<Note[]> {
    try {
      return JSON.parse(await readFile(this.file, 'utf8')) as Note[];
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') return [];
      throw error;
    }
  }

  /** Writes one at a time: two requests must not overwrite each other's note. */
  add(text: string): Promise<Note> {
    const next = this.queue.then(async () => {
      await mkdir(this.directory, { recursive: true });
      const note: Note = { id: randomUUID(), text, at: new Date().toISOString() };
      const following = `${this.file}.next`;
      await writeFile(following, JSON.stringify([...(await this.list()), note]));
      await rename(following, this.file);
      return note;
    });
    this.queue = next.catch(() => undefined);
    return next;
  }
}
