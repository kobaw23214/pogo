// Addresses are relative: the platform serves the page under a path of its own.
export const page = `<!doctype html>
<html lang="zh"><meta charset="utf-8"><title>便签（JS）</title>
<h1>便签（JS）</h1>
<form id="add"><input name="text" placeholder="写一条" required><button>记下</button></form>
<ul id="notes"></ul>
<script>
const list = document.querySelector('#notes');
async function load() {
  const { notes } = await (await fetch('api/notes')).json();
  list.replaceChildren(...notes.map(note => Object.assign(document.createElement('li'), { textContent: note.text })));
}
document.querySelector('#add').onsubmit = async event => {
  event.preventDefault();
  const field = event.target.elements.text;
  await fetch('api/notes', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text: field.value }) });
  field.value = '';
  load();
};
load();
</script></html>
`;
