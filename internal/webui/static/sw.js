// SPDX-License-Identifier: AGPL-3.0-only
// Service worker template. The build (pwa plugin in vite.config.ts) replaces the two placeholders
// below and emits the result as sw.js. Scope: app shell only. The worker never answers /api,
// /healthz, /readyz or any request that is not an exact GET of a precached shell file, and it never
// stores a response in the cache other than during installation.
'use strict';

const BUILD_ID = '797600d04b32aa10df8257ebb56fef959d395320';
const SHELL = /** @type {string[]} */ (JSON.parse('["index.html","manifest.webmanifest","icon.svg","icon-192.png","icon-512.png","icon-maskable-512.png","apple-touch-icon.png","favicon-32.png","assets/ConfirmDestructiveDialog-BeR0uvR3.js","assets/circle-check-9iGT29V3.js","assets/client-BuL2sz6E.js","assets/cm-Eear2Nxc.js","assets/feature-3flVKbDD.js","assets/feature-B8gPylQy.js","assets/feature-BJCAGAFs.js","assets/feature-BOR_WSv8.css","assets/feature-BVvus33E.css","assets/feature-BXrbnqoD.css","assets/feature-Bb6ZvVSj.css","assets/feature-BzsSHduT.css","assets/feature-C6h3zj54.js","assets/feature-CI4r7GMJ.css","assets/feature-CJAqrx9n.js","assets/feature-CT0qVOZf.js","assets/feature-CUozdSH0.js","assets/feature-CcmNu6zM.js","assets/feature-Cg0P_Znf.js","assets/feature-CmYyDzzF.js","assets/feature-Cwn1L_43.css","assets/feature-D0lNmvbl.js","assets/feature-D8yUcaW6.js","assets/feature-DEufhFGo.js","assets/feature-DFsXZ0aV.css","assets/feature-DUrwG4Gi.css","assets/feature-DXXwC7JP.css","assets/feature-D_WSXIt0.css","assets/feature-DcratBpK.js","assets/feature-DjePcL3q.js","assets/feature-Dq3Jc-in.js","assets/feature-DzKj-AXr.js","assets/feature-FJ9TMwhs.css","assets/feature-FhOLAaaA.css","assets/feature-TAIK-rSh.css","assets/feature-f6n7B0CB.css","assets/feature-pZBbtjLM.css","assets/format-BRxmhtg6.js","assets/format-BlwxehPh.css","assets/i18n-3Zpetlpq.js","assets/index-BgtSfxJK.css","assets/index-sDiNBHCZ.js"]'));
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
