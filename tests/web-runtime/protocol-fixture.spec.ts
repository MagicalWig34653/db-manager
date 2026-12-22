// SPDX-License-Identifier: AGPL-3.0-only
import { test, expect } from './protocol-fixture';

test.describe('system protocol guard', () => {
  test('a mailto link and window.open are blocked and recorded', async ({ page }) => {
    test.fail(true, 'the guard must fail a test that reaches a system protocol');
    await page.goto('data:text/html,<a href="mailto:someone@example.org">mail</a>');
    await page.getByRole('link', { name: 'mail' }).click();
    await expect.poll(() => page.url()).toContain('data:');
  });
});
