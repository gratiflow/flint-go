// Only the app's Worker and AudioWorklet scripts are provisioned by this host.
// The Speech engine is solely responsible for installing and reading model files.
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()))
self.addEventListener('fetch', event => {
  if (new URL(event.request.url).pathname.endsWith('.js')) {
    event.respondWith(caches.open('scripts').then(cache => cache.match(event.request)).then(hit => hit || fetch(event.request)))
  }
})
