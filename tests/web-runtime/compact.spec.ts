// SPDX-License-Identifier: AGPL-3.0-only
// Phone and tablet in the real Go embed: two view menus instead of the tab rows, SQL batch help collapsed.
import { test, expect } from './protocol-fixture';
import { readFileSync } from 'node:fs';
const settings = JSON.parse(readFileSync(process.env.DBM_TEST_CONFIG!, 'utf8'));

for (const [device, width, height] of [['phone', 390, 844], ['tablet', 820, 1180], ['computer', 1440, 1000]] as const) {
  test(`${device}: view menus on small screens, tab rows on a computer, SQL batch help collapsed`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await page.goto('/');
    const sidebar = page.getByRole('button', { name: 'Navigation öffnen' });
    await page.getByRole('button', { name: 'Serverzugang' }).click();
    await page.getByLabel('Zugangsschlüssel').fill(settings.token);
    await page.getByRole('button', { name: 'Übernehmen' }).click();
    await page.getByRole('main').getByRole('button', { name: 'Verbindung hinzufügen', exact: true }).click();
    await page.getByLabel('Datenbank', { exact: true }).fill('browser_fixture');
    await page.getByRole('button', { name: 'Verbinden', exact: true }).click();
    // The catalog lives in the sidebar, which is a drawer on a phone.
    if (await sidebar.isVisible()) await sidebar.click();
    await page.getByRole('button', { name: 'f4_rows' }).click();
    await expect(page.getByRole('region', { name: 'Tabellenarbeitsplatz', exact: true })).toBeVisible();

    const tableMenu = page.getByRole('combobox', { name: 'Diese Tabelle' });
    const databaseMenu = page.getByRole('combobox', { name: 'Ganze Datenbank browser_fixture' });
    if (device === 'computer') {
      await expect(page.locator('nav.workspace-tabs')).toHaveCount(2);
      await expect(tableMenu).toHaveCount(0);
      await expect(databaseMenu).toHaveCount(0);
      await page.getByRole('navigation', { name: 'Arbeitsbereich' }).getByRole('button', { name: 'SQL-Stapel', exact: true }).click();
    } else {
      await expect(page.locator('nav.workspace-tabs')).toHaveCount(0);
      await expect(tableMenu).toContainText('Daten');
      await expect(databaseMenu).toContainText('Funktion wählen');
      await databaseMenu.click();
      await page.getByRole('option', { name: 'SQL-Stapel', exact: true }).click();
    }
    const help = page.getByTestId('sql-batch-panel').locator('details');
    await expect(help.locator('summary')).toHaveText('Hinweise und Grenzen');
    await expect(help).not.toHaveAttribute('open');
    await expect(help.locator('pre')).toBeHidden();
    await help.locator('summary').click();
    await expect(help.locator('pre')).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  });
}

test('phone: a failed statement names its cause', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  await page.getByRole('button', { name: 'Serverzugang' }).click();
  await page.getByLabel('Zugangsschlüssel').fill(settings.token);
  await page.getByRole('button', { name: 'Übernehmen' }).click();
  await page.getByRole('main').getByRole('button', { name: 'Verbindung hinzufügen', exact: true }).click();
  await page.getByLabel('Datenbank', { exact: true }).fill('browser_fixture');
  await page.getByRole('button', { name: 'Verbinden', exact: true }).click();
  for (const [sql, cause] of [
    ['SELEC * FROM f4_rows', 'Die Datenbank versteht die Anweisung nicht.'],
    ['SELECT * FROM does_not_exist', 'Eine Datenbank, Tabelle oder Spalte mit diesem Namen gibt es nicht.'],
  ]) {
    await page.getByRole('textbox', { name: 'SQL-Abfrage', exact: true }).fill(sql);
    await page.getByRole('button', { name: 'Abfrage ausführen' }).click();
    await expect(page.getByRole('main').getByText(cause)).toBeVisible();
  }
});
