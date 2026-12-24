const form = document.getElementById('edit'), state = document.getElementById('state');
const upload = (input, done) => input.addEventListener('change', async () => {
  const file = input.files[0];
  if (!file) return;
  state.textContent = 'Uploading…';
  try {
    const body = new FormData();
    body.append('file', file);
    const answer = await fetch('/api/files?public=1', { method: 'POST', body, headers: { Accept: 'application/json' } });
    const out = await answer.json().catch(() => ({}));
    if (!answer.ok) throw new Error(out.error || 'The image was not saved, try again.');
    done(out.url, file.name.replace(/\.[^.]*$/, '').replace(/[\[\]\\]/g, ' '));
    state.textContent = 'Image added.';
  } catch (error) { state.textContent = error.message; }
  input.value = '';
});
upload(document.getElementById('add'), (url, name) => {
  const text = form.elements.body;
  text.setRangeText(`\n![${name}](${url}?w=1600)\n`, text.selectionStart, text.selectionEnd, 'end');
  changed = true;
});
upload(document.getElementById('cover'), url => { form.elements.image.value = url; changed = true; });
let changed = false;
form.addEventListener('input', () => { changed = true; });
let checked = false;
form.addEventListener('submit', async event => {
  if (checked) { changed = false; return; }
  // After a long time the visitor is signed out, then sending the form would lose the text.
  event.preventDefault();
  const button = event.submitter;
  try {
    const answer = await fetch('/admin/posts', { redirect: 'manual' });
    if (!answer.ok) { state.textContent = 'You are signed out. Sign in in another tab, then press the button again.'; return; }
  } catch { state.textContent = 'No connection. Your text is still here, try again.'; return; }
  checked = true;
  form.requestSubmit(button);
});
addEventListener('beforeunload', event => { if (changed) event.preventDefault(); });
document.getElementById('delete')?.addEventListener('submit', event => { if (!confirm('Delete this post?')) event.preventDefault(); else changed = false; });
