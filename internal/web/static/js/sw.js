// Shows browser notifications; it keeps no pages and no data.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", event => event.waitUntil(self.clients.claim()));

self.addEventListener("push", event => {
  const n = event.data?.json() ?? {};
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    if (windows.some(w => w.focused && w.url === n.url)) return;
    await self.registration.showNotification(n.title || "goish", { body: n.body, tag: n.tag, renotify: Boolean(n.tag), icon: "ICON", badge: "ICON", data: { url: n.url } });
  })());
});

self.addEventListener("notificationclick", event => {
  event.notification.close();
  const url = new URL(event.notification.data?.url || "/", self.location.origin);
  if (url.origin !== self.location.origin) return;
  event.waitUntil((async () => {
    const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    const same = windows.find(w => w.url === url.href);
    return same ? same.focus() : self.clients.openWindow(url.href);
  })());
});
