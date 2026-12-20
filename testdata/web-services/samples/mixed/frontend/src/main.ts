import './style.css';
import { arrange, summary, type Note } from './notes';

const list = document.querySelector<HTMLUListElement>('#notes')!;
const count = document.querySelector<HTMLParagraphElement>('#count')!;

async function load(): Promise<void> {
  const answer = await fetch('api/notes');
  const { notes } = await answer.json() as { notes: Note[] };
  const arranged = arrange(notes);
  count.textContent = summary(arranged);
  list.replaceChildren(...arranged.map(note => Object.assign(document.createElement('li'), { textContent: note.text })));
}

document.querySelector<HTMLFormElement>('#add')!.onsubmit = async event => {
  event.preventDefault();
  const field = (event.target as HTMLFormElement).elements.namedItem('text') as HTMLInputElement;
  await fetch('api/notes', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: field.value }),
  });
  field.value = '';
  await load();
};

void load();
