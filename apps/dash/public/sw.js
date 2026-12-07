// Personal OS service worker.
// Caches ONLY static, content-hashed build assets (/assets/*) and icons.
// API responses, events, login and HTML are never cached, so no information
// about the computer is stored by the service worker.
const CACHE = "pc-static-v1";
const STATIC = /^\/(assets\/.+|icon\.svg|icon-192\.png|icon-512\.png|manifest\.webmanifest)$/;

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches.keys().then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k)))).then(() => self.clients.claim()),
  );
});
self.addEventListener("fetch", (event) => {
  const url = new URL(event.request.url);
  if (event.request.method !== "GET" || url.origin !== self.location.origin || !STATIC.test(url.pathname)) return;
  event.respondWith(
    caches.open(CACHE).then(async (cache) => {
      const hit = await cache.match(event.request);
      if (hit) return hit;
      const res = await fetch(event.request);
      if (res.ok && res.type === "basic") void cache.put(event.request, res.clone());
      return res;
    }),
  );
});
