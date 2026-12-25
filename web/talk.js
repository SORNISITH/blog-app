const send = async (url, body, method = 'POST') => {
  const answer = await fetch(url, { method, headers: { 'Content-Type': 'application/json', Accept: 'application/json' }, body: JSON.stringify(body) }).catch(() => { throw new Error('No connection, try again.'); });
  const out = answer.status === 204 ? {} : await answer.json().catch(() => ({}));
  if (!answer.ok) throw new Error(out.error || (answer.status === 401 ? 'You are signed out, sign in again.' : 'Not sent, try again.'));
  return out;
};
const onSend = (form, state, work) => form.addEventListener('submit', async event => {
  event.preventDefault();
  const button = form.querySelector('button');
  button.disabled = true;
  try { state.textContent = await work(); form.reset(); } catch (error) { state.textContent = error.message; }
  button.disabled = false;
});

const join = document.getElementById('join');
onSend(join, join.nextElementSibling, async () => (await send('/api/newsletter', { email: join.elements.email.value, website: join.elements.website.value })).message);

const talk = document.getElementById('talk');
if (talk) {
  const url = '/api/comments?topic=' + encodeURIComponent(talk.dataset.topic), list = talk.querySelector('ul'), form = talk.querySelector('form'), state = talk.querySelector('[role=status]');
  const load = async () => {
    const page = await (await fetch(url, { headers: { Accept: 'application/json' } })).json();
    if (!page.items) return;
    list.replaceChildren(...page.items.map(c => {
      const li = document.createElement('li'), name = document.createElement('b'), info = document.createElement('small'), text = document.createElement('div');
      name.textContent = c.name;
      info.textContent = c.approved ? new Date(c.created_at).toLocaleDateString(document.documentElement.lang) : 'only you see it until we have checked it';
      text.textContent = c.text;
      li.append(name, info, text);
      if (c.reply) { const reply = document.createElement('blockquote'); reply.textContent = c.reply; li.append(reply); }
      if (page.mine.includes(c.id)) {
        const button = document.createElement('button');
        button.textContent = 'Delete';
        button.className = 'link';
        button.onclick = async () => { if (confirm('Delete your comment?')) try { await send('/api/comments/' + c.id, {}, 'DELETE'); await load(); } catch (error) { state.textContent = error.message; } };
        li.append(button);
      }
      return li;
    }));
    form.hidden = !page.signed_in;
    document.getElementById('signin').hidden = page.signed_in;
    talk.hidden = false;
  };
  onSend(form, state, async () => { await send('/api/comments', { topic: talk.dataset.topic, text: form.elements.text.value }); await load(); return 'Thank you. We check comments before everyone sees them.'; });
  load().catch(() => {});
}
document.getElementById('news')?.addEventListener('submit', event => { if (!confirm('Send this post to everyone on the newsletter?')) event.preventDefault(); });
