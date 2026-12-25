// Keeps the look of the app for bad connections. Messages are never stored here.
const shell = 'elbow-1', files = ['/static/base.css', '/static/theme.css', '/static/app.js', '/static/icon.svg'];
addEventListener('install', e => { e.waitUntil(caches.open(shell).then(c => c.addAll(files))); skipWaiting(); });
addEventListener('activate', e => e.waitUntil(caches.keys().then(ks => Promise.all(ks.filter(k => k !== shell).map(k => caches.delete(k)))).then(() => clients.claim())));
const away = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>No connection</title><body style="font:18px system-ui;background:#ffd3c0;color:#1d2452;display:grid;place-items:center;min-height:90vh;text-align:center"><div><h1>No connection</h1><p>Your messages are waiting on the server.</p><p><a href="/app" style="color:inherit">Try again</a></p></div>`;
addEventListener('fetch', e => {
  const u = new URL(e.request.url);
  if (e.request.method !== 'GET' || u.origin !== location.origin) return;
  if (e.request.mode === 'navigate') e.respondWith(fetch(e.request).catch(() => new Response(away, { status: 503, headers: { 'Content-Type': 'text/html; charset=utf-8' } })));
  else if (files.includes(u.pathname)) e.respondWith(fetch(e.request).catch(() => caches.match(e.request)));
});
