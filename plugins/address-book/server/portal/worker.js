// Cache only public resources. Session and address data never enter Cache Storage.
const shell = ['/', '/app.js', '/book.js', '/style.css', '/devices.svg', '/icon.svg'];
const cacheName = 'tailremote-shell-v1';
self.addEventListener('install', event => event.waitUntil(
  caches.open(cacheName).then(cache => cache.addAll(shell)).then(() => self.skipWaiting())
));
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));
self.addEventListener('fetch', event => {
  const url = new URL(event.request.url);
  if (event.request.method !== 'GET' || url.origin !== self.location.origin ||
      !shell.includes(url.pathname) || url.search) return;
  event.respondWith(fetch(event.request).then(async response => {
    if (response.ok && !response.redirected) {
      const cache = await caches.open(cacheName);
      await cache.put(event.request, response.clone());
    }
    return response;
  }).catch(() => caches.match(event.request, {cacheName})));
});
