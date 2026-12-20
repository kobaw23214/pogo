// Pogo's service worker (parity list #2, 11-15). It is here for two things and
// nothing else: so the app can be put on a home screen, and so a system
// notification can be shown where a page cannot show one itself (a phone's
// browser, an app opened from the home screen) — and taken back to its
// conversation when it is clicked.
//
// It caches nothing and handles no requests: every request goes to the network
// exactly as it would without it. It keeps no push subscription; nothing is
// sent to it from outside the page.

self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(self.clients.claim());
});

/** A page of this app, by the address it asked to open (same origin only). */
function sameOrigin(url) {
  try {
    const parsed = new URL(url, self.location.origin);
    return parsed.origin === self.location.origin ? parsed.href : null;
  } catch {
    return null;
  }
}

// A notification the page asked this worker to show was clicked: bring a page
// of the app forward and tell it which conversation to open; with no page
// left, open the conversation's own address.
self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const data = event.notification.data || {};
  const sessionId = typeof data.sessionId === "string" ? data.sessionId : "";
  const service = typeof data.service === "string" ? data.service : "";
  event.waitUntil((async () => {
    const pages = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    const page = pages.find((client) => client.id === data.clientId) || pages.find((client) => client.focused) || pages[0];
    if (page) {
      await page.focus().catch(() => undefined);
      page.postMessage({ type: "pogo:notification-open", sessionId, service });
      return;
    }
    const url = typeof data.url === "string" ? sameOrigin(data.url) : null;
    if (url) await self.clients.openWindow(url);
  })());
});
