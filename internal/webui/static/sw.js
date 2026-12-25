// SPDX-License-Identifier: AGPL-3.0-only
// Service worker template. The build (pwa plugin in vite.config.ts) replaces the two placeholders
// below and emits the result as sw.js. Scope: app shell only. The worker never answers /api,
// /healthz, /readyz or any request that is not an exact GET of a precached shell file, and it never
// stores a response in the cache other than during installation.
'use strict';

const BUILD_ID = 'd58394dce2132679ea8f5d3b4744acdd1a19e389';
const SHELL = /** @type {string[]} */ (JSON.parse('["index.html","manifest.webmanifest","icon.svg","icon-192.png","icon-512.png","icon-maskable-512.png","apple-touch-icon.png","favicon-32.png","assets/ConfirmDestructiveDialog-DwNDhxrk.js","assets/circle-check-BHesgAP9.js","assets/client-Cj80omvM.js","assets/cm-CF8Pt_0E.js","assets/feature-8KjzD_Fy.css","assets/feature-ADYQo2EN.css","assets/feature-BUKdabbx.js","assets/feature-BVvus33E.css","assets/feature-BXrbnqoD.css","assets/feature-Bb6ZvVSj.css","assets/feature-Bj5Rp1Xf.js","assets/feature-Bz6rGWYe.js","assets/feature-BzsSHduT.css","assets/feature-C1bCpP5X.js","assets/feature-C8Dlomvc.js","assets/feature-CASQhcb9.js","assets/feature-Cc6SmiW6.js","assets/feature-CnF38YcC.css","assets/feature-D1NcWqkA.js","assets/feature-D63LOMCc.js","assets/feature-D7kNAR_o.js","assets/feature-DFsXZ0aV.css","assets/feature-DT9eEG58.js","assets/feature-DTDBFloX.js","assets/feature-DUrwG4Gi.css","assets/feature-DXXwC7JP.css","assets/feature-D_WSXIt0.css","assets/feature-DmaJr81v.js","assets/feature-FJ9TMwhs.css","assets/feature-FhOLAaaA.css","assets/feature-KVIkGijW.js","assets/feature-MIMROlzK.js","assets/feature-TAIK-rSh.css","assets/feature-VykwiUTY.js","assets/feature-f6n7B0CB.css","assets/feature-mFb0BV8q.js","assets/feature-pZBbtjLM.css","assets/format-BAR4qWR1.js","assets/format-BlwxehPh.css","assets/i18n-Cq_Mxvn6.js","assets/index-CTi_yBn3.css","assets/index-l14wrQ5z.js"]'));
const CACHE_PREFIX = 'db-manager-shell-';
const CACHE_NAME = CACHE_PREFIX + BUILD_ID;
const sw = /** @type {ServiceWorkerGlobalScope} */ (/** @type {unknown} */ (self));
const shellURLs = new Set(SHELL.map((file) => new URL(file, sw.registration.scope).href));
const indexURL = new URL('index.html', sw.registration.scope).href;
const rootURL = new URL('./', sw.registration.scope).href;

sw.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE_NAME).then(async (cache) => {
      // Fetch past the HTTP cache so a half-updated server cannot poison the shell cache.
      for (const url of shellURLs) {
        const response = await fetch(new Request(url, { cache: 'reload', credentials: 'omit' }));
        if (!response.ok) {
          throw new Error('Shell file unavailable: ' + url);
        }
        await cache.put(url, response);
      }
    }),
  );
});

sw.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((names) =>
        Promise.all(
          names
            .filter((name) => name.startsWith(CACHE_PREFIX) && name !== CACHE_NAME)
            .map((name) => caches.delete(name)),
        ),
      )
      .then(() => sw.clients.claim()),
  );
});

sw.addEventListener('message', (event) => {
  if (event.data && event.data.type === 'SKIP_WAITING') {
    void sw.skipWaiting();
  }
});

sw.addEventListener('fetch', (event) => {
  const request = event.request;
  // Anything outside the narrow shell whitelist is left to the browser untouched.
  if (request.method !== 'GET' || request.headers.has('authorization')) {
    return;
  }
  const url = new URL(request.url);
  if (url.origin !== sw.location.origin) {
    return;
  }
  const clean = url.origin + url.pathname;
  if (request.mode === 'navigate') {
    if (clean === rootURL || clean === indexURL) {
      event.respondWith(navigate(request));
    }
    return;
  }
  if (shellURLs.has(clean) && url.search === '') {
    event.respondWith(shellFile(request, clean));
  }
});

/** Network first so a new release is picked up; the cached shell only answers when the network fails. */
async function navigate(request) {
  try {
    return await fetch(request);
  } catch (error) {
    const cached = await caches.match(indexURL, { cacheName: CACHE_NAME });
    if (cached) {
      return cached;
    }
    throw error;
  }
}

async function shellFile(request, clean) {
  const cached = await caches.match(clean, { cacheName: CACHE_NAME });
  return cached || fetch(request);
}
