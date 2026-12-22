// SPDX-License-Identifier: AGPL-3.0-only
// Every browser test uses this `test`: a mailto:, tel: or sms: link or window.open would hand over to a program on the
// machine that runs the tests (and steal focus), so it is blocked and fails the test.
import { test as base, expect, type Page } from '@playwright/test';

const SYSTEM_PROTOCOL = /^(mailto|tel|sms):/i;

export const test = base.extend<{ blockSystemProtocols: void }>({
  blockSystemProtocols: [async ({ context }, use) => {
    const attempts: string[] = [];
    await context.exposeBinding('reportSystemProtocol', (_source, url: string) => { attempts.push(url); });
    await context.addInitScript((source) => {
      const blocked = new RegExp(source, 'i');
      const report = (url: string) => (window as unknown as { reportSystemProtocol(u: string): void }).reportSystemProtocol(url);
      window.addEventListener('click', (event) => {
        const link = (event.target as Element | null)?.closest?.('a[href]');
        const href = link?.getAttribute('href') ?? '';
        if (blocked.test(href)) { event.preventDefault(); report(href); }
      }, true);
      const open = window.open.bind(window);
      window.open = (url?: string | URL, ...rest) => {
        if (url && blocked.test(String(url))) { report(String(url)); return null; }
        return open(url, ...rest);
      };
    }, SYSTEM_PROTOCOL.source);
    context.on('request', (request) => { if (SYSTEM_PROTOCOL.test(request.url())) attempts.push(request.url()); });
    await use();
    expect(attempts, 'the page tried to open a mailto:/tel:/sms: link').toEqual([]);
  }, { auto: true }],
});

export { expect, type Page };
