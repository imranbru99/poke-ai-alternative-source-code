(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  $$('[data-toggle]').forEach(b => b.onclick = () => document.getElementById(b.dataset.toggle).classList.toggle('open'));
  $$('[data-submit]').forEach(s => s.onchange = () => s.form.submit());
  $$('[data-print]').forEach(b => b.onclick = () => print());
  document.addEventListener('submit', e => { const b = e.submitter; if (b && b.dataset.confirm && !confirm(b.dataset.confirm)) e.preventDefault(); });
  const links = $$('aside nav a').filter(a => location.pathname === a.pathname || (!['/app', '/admin'].includes(a.pathname) && location.pathname.startsWith(a.pathname + '/')));
  if (links.length) links.at(-1).classList.add('on');
  if (document.body.classList.contains('app')) {
    const es = new EventSource('/app/live'); window.live = es;
    addEventListener('pagehide', () => es.close()); addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
    es.addEventListener('notification', e => {
      const d = JSON.parse(e.data), u = $('#unread'); u.hidden = false; u.textContent = +(u.textContent || 0) + 1;
      const t = document.createElement('a'); t.className = 'toast'; t.textContent = d.title; t.href = d.href || '/app/notifications'; document.body.append(t); setTimeout(() => t.remove(), 6000);
    });
  }
})();
(() => {
  if ('serviceWorker' in navigator && document.body.classList.contains('app')) navigator.serviceWorker.register('/sw.js').catch(() => {});
  const zone = document.getElementById('zone');
  if (zone && zone.dataset.zone === 'UTC') {
    const here = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (here && here !== 'UTC') { zone.querySelector('b').textContent = here; zone.timezone.value = here; zone.hidden = false; }
  }
  const thread = document.getElementById('thread'), rail = document.getElementById('rail'), say = document.getElementById('say');
  if (!thread || !say) return;
  const old = new URLSearchParams(location.search).has('before');
  const down = () => { if (!old) scrollTo(0, document.documentElement.scrollHeight); };
  let busy = false, again = false;
  const refresh = async () => {
    if (old) return;
    if (busy) { again = true; return; }
    busy = true;
    try {
      const r = await fetch('/app/thread');
      if (r.ok && !r.redirected) {
        const d = new DOMParser().parseFromString(await r.text(), 'text/html'), next = d.getElementById('thread');
        if (next) {
          const end = innerHeight + scrollY > document.documentElement.scrollHeight - 160;
          const open = [...thread.querySelectorAll('details[open]')].map(x => x.closest('article').id + '/' + x.querySelector('summary').textContent);
          thread.replaceChildren(...next.childNodes); rail.replaceChildren(...d.getElementById('rail').childNodes);
          thread.querySelectorAll('details').forEach(x => { if (open.includes(x.closest('article').id + '/' + x.querySelector('summary').textContent)) x.open = true; });
          if (end) down();
        }
      }
    } catch { } finally { busy = false; if (again) { again = false; refresh(); } }
  };
  window.live?.addEventListener('thread', refresh);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
  setInterval(refresh, 60000);
  document.addEventListener('submit', async e => {
    const f = e.target;
    if (e.defaultPrevented || !f.matches('.press form, .say')) return;
    e.preventDefault();
    const b = f.querySelector('button'); b.disabled = true;
    try { await fetch(f.action, { method: 'POST', body: new URLSearchParams(new FormData(f)), redirect: 'manual' }); if (f.matches('.say')) { say.value = ''; say.style.height = ''; } await refresh(); down(); }
    catch { alert('No connection. Try again.'); }
    b.disabled = false;
  });
  say.addEventListener('input', () => { say.style.height = ''; say.style.height = say.scrollHeight + 2 + 'px'; });
  say.addEventListener('keydown', e => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (say.value.trim()) say.form.requestSubmit(); } });
  if (!location.hash) down();
})();
