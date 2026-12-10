// hopper's service worker exists only so Chrome can install the page as an
// app. It caches nothing: every request goes to hopper up as if there were no
// worker, so the page is never stale and never shown offline.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));
