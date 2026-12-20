export interface Note { id: string; text: string; at: string }

/** Newest first; notes without text are left out. */
export function arrange(notes: Note[]): Note[] {
  return notes.filter(note => note.text.trim() !== '').sort((a, b) => b.at.localeCompare(a.at));
}

export function summary(notes: Note[]): string {
  return notes.length === 0 ? '还没有便签' : `共 ${notes.length} 条`;
}
