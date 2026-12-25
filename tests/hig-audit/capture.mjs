// SPDX-License-Identifier: AGPL-3.0-only
// HIG audit capture: every view at phone, tablet and desktop width, light and dark, with metrics.
import { chromium } from 'playwright';
import AxeBuilder from '@axe-core/playwright';
import { writeFileSync } from 'node:fs';

const { BASE, TOKEN, OUT } = process.env;
const widths = [390, 820, 1280];
// ONLY_WIDTH=820 adds the state views (loading, error, empty) at one width without repeating the full run.
const onlyWidth = Number(process.env.ONLY_WIDTH) || null;
const stateSteps = /^(token-dialog|home-token|connect-dialog|sql-error|loading-|error-|not-found|empty-database|sqlite)/;
const heights = { 390: 844, 820: 1180, 1280: 800 };
const report = [];
const failures = [];

const browser = await chromium.launch();
const context = await browser.newContext({ locale: 'de-DE', viewport: { width: 1280, height: 800 } });
const page = await context.newPage();
page.setDefaultTimeout(6000);
const pause = (ms) => page.waitForTimeout(ms);

function measure() {
  const visible = (e) => {
    const r = e.getBoundingClientRect();
    const s = getComputedStyle(e);
    return r.width > 1 && r.height > 1 && s.visibility !== 'hidden' && s.display !== 'none';
  };
  const label = (e) => (e.getAttribute('aria-label') || e.innerText || e.getAttribute('placeholder') || e.tagName).trim().slice(0, 40);
  const small = [];
  for (const e of document.querySelectorAll('button, a[href], input, select, textarea, summary, [role=tab]')) {
    if (!visible(e)) continue;
    const r = e.getBoundingClientRect();
    if (r.height < 28 || r.width < 28) small.push(`${label(e)} ${Math.round(r.width)}x${Math.round(r.height)}`);
  }
  const tiny = new Set();
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const e = n.parentElement;
    if (!n.textContent.trim() || !visible(e)) continue;
    const size = parseFloat(getComputedStyle(e).fontSize);
    if (size < 11) tiny.add(`${size}px "${n.textContent.trim().slice(0, 30)}"`);
  }
  const clipped = [];
  for (const e of document.querySelectorAll('body *')) {
    if (!visible(e)) continue;
    const r = e.getBoundingClientRect();
    if (r.right > window.innerWidth + 2 && r.left < window.innerWidth) {
      let p = e.parentElement;
      let scrolls = false;
      for (; p; p = p.parentElement) if (/auto|scroll/.test(getComputedStyle(p).overflowX)) scrolls = true;
      if (!scrolls) clipped.push(`${e.tagName}.${String(e.className).slice(0, 40)} right=${Math.round(r.right)}`);
    }
  }
  return {
    overflowX: document.documentElement.scrollWidth - window.innerWidth,
    small: small.slice(0, 25),
    smallCount: small.length,
    tiny: [...tiny].slice(0, 12),
    clipped: clipped.slice(0, 8),
    title: document.title,
    h1: [...document.querySelectorAll('h1')].filter(visible).map((h) => h.innerText),
  };
}

async function shot(name, { sizes = widths, axe = true } = {}) {
  // With ONLY every multi-width view is taken at all widths.
  for (const width of onlyWidth ? [onlyWidth] : process.env.ONLY && sizes.length > 1 ? widths : sizes) {
    await page.setViewportSize({ width, height: heights[width] });
    for (const scheme of ['light', 'dark']) {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
      await pause(200);
      const file = `${name}__${width}__${scheme}.png`;
      await page.screenshot({ path: `${OUT}/${file}`, fullPage: true });
      const metrics = await page.evaluate(measure);
      if (axe && !process.env.ONLY) {
        const result = await new AxeBuilder({ page }).analyze();
        metrics.axe = result.violations.map((v) => ({
          id: v.id,
          impact: v.impact,
          nodes: v.nodes.length,
          sample: v.nodes.slice(0, 3).map((n) => `${n.target.join(' ')} :: ${(n.any[0]?.message ?? '').slice(0, 140)}`),
        }));
      }
      report.push({ file, ...metrics });
    }
  }
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.emulateMedia({ colorScheme: 'light' });
}

async function step(name, fn) {
  if (process.env.ONLY && !new RegExp(process.env.ONLY).test(name)) return;
  if (onlyWidth && !stateSteps.test(name)) return;
  try {
    await fn();
  } catch (error) {
    failures.push(`${name}: ${String(error).split('\n')[0]}`);
    await page.screenshot({ path: `${OUT}/FAILED-${name}.png` }).catch(() => {});
    await page.keyboard.press('Escape').catch(() => {});
  }
}

const click = (name, exact = true) => page.getByRole('button', { name, exact }).first().click();
const go = async (hash, ms = 1200) => {
  await page.evaluate((h) => (location.hash = h), hash);
  await pause(ms);
};

async function connect(driver, database, user = 'auditor', password = 'auditpw-only') {
  await click('Verbindung hinzufügen');
  if (driver === 'mysql') await click('MySQL / MariaDB', false);
  await page.getByLabel('Datenbank', { exact: true }).fill(database);
  if (driver === 'mysql') {
    await page.getByLabel('Host', { exact: true }).fill('localhost');
    await page.getByLabel('Port', { exact: true }).fill('13399');
    await page.getByLabel('Benutzername').fill(user);
    await page.getByLabel('Passwort', { exact: true }).fill(password);
  }
  await click('Verbinden');
  await pause(2000);
}

async function fresh() {
  await page.goto(BASE);
  await pause(1000);
  await click('Serverzugang');
  await page.getByLabel('Zugangsschlüssel').fill(TOKEN);
  await click('Übernehmen');
  await pause(800);
}

// --- Start, token, connection dialog -------------------------------------------------------------
await page.goto(BASE);
await pause(1500);
await shot('01-home-no-token');
await step('token-dialog', async () => {
  await click('Serverzugang');
  await pause(500);
  await shot('02-token-dialog');
  await page.getByLabel('Zugangsschlüssel').fill('wrong-token-wrong-token-wrong-token-xx');
  await click('Übernehmen');
  await pause(1500);
  await shot('03-token-wrong', { sizes: [390, 1280] });
});
await step('home-token', async () => {
  await fresh();
  await shot('04-home-token');
});
await step('connect-dialog', async () => {
  await click('Verbindung hinzufügen');
  await pause(500);
  await shot('05-connect-sqlite');
  await click('MySQL / MariaDB', false);
  await shot('06-connect-mysql', { sizes: [390, 1280] });
  await page.getByLabel('Datenbank', { exact: true }).fill('bookshop');
  await page.getByLabel('Host', { exact: true }).fill('localhost');
  await page.getByLabel('Port', { exact: true }).fill('13399');
  await page.getByLabel('Benutzername').fill('auditor');
  await page.getByLabel('Passwort', { exact: true }).fill('falsch');
  await click('Verbindung testen');
  await pause(2000);
  await shot('07-connect-wrong-password', { sizes: [390, 1280] });
  await page.getByLabel('Passwort', { exact: true }).fill('auditpw-only');
  await click('Verbindung testen');
  await pause(1500);
  await shot('08-connect-test-ok', { sizes: [390] });
  await click('Verbinden');
  await pause(2500);
});

// --- Server level --------------------------------------------------------------------------------
await step('home-connected', async () => {
  await go('#/');
  await shot('09-home-connected');
});
for (const tab of ['uebersicht', 'benutzer', 'monitor', 'serververwaltung']) {
  await step(`server-${tab}`, async () => {
    await go(`#/server/${tab}`, 2500);
    await shot(`10-server-${tab}`);
  });
}

// --- Database level ------------------------------------------------------------------------------
const databaseTabs = ['sql', 'uebersicht', 'tabelle-anlegen', 'export', 'import', 'suche', 'programmobjekte', 'sql-stapel', 'datenbank-aktionen', 'wartung', 'praefix-stapel'];
for (const tab of databaseTabs) {
  await step(`db-${tab}`, async () => {
    await go(`#/db/bookshop/${tab}`, 2200);
    await shot(`20-db-${tab}`);
  });
}

// --- SQL editor states ---------------------------------------------------------------------------
async function sql(text) {
  await go('#/db/bookshop/sql');
  const editor = page.locator('.cm-content').first();
  await editor.click();
  await page.keyboard.press('ControlOrMeta+a');
  await page.keyboard.press('Delete');
  await page.keyboard.insertText(text);
  await page.keyboard.press('Escape');
  await page.keyboard.press('ControlOrMeta+Enter');
  await pause(1800);
}
await step('sql-result', async () => {
  await sql('SELECT * FROM customers ORDER BY id LIMIT 120');
  await shot('30-sql-result');
});
await step('sql-empty', async () => {
  await sql('SELECT * FROM empty_table');
  await shot('31-sql-empty-result', { sizes: [390, 1280] });
});
await step('sql-error', async () => {
  await sql('SELEC * FORM customers');
  await shot('32-sql-error', { sizes: [390, 1280] });
});

// --- Table level ---------------------------------------------------------------------------------
const tableTabs = ['daten', 'spalten', 'indizes', 'definition', 'export', 'import', 'ersetzen', 'sql-stapel', 'operationen', 'wartung', 'partitionen'];
for (const tab of tableTabs) {
  await step(`table-${tab}`, async () => {
    await go(`#/db/bookshop/schema/bookshop/tabelle/customers/${tab}`, 2500);
    await shot(`40-table-${tab}`);
  });
}
await step('table-long', async () => {
  await go('#/db/bookshop/schema/bookshop/tabelle/quarterly_revenue_report_by_region_and_sales_channel_archive/daten', 2500);
  await shot('41-table-long-names');
});
await step('table-empty', async () => {
  await go('#/db/bookshop/schema/bookshop/tabelle/empty_table/daten', 2500);
  await shot('42-table-empty');
});
await step('table-fk', async () => {
  await go('#/db/bookshop/schema/bookshop/tabelle/orders/daten', 2500);
  await shot('43-table-orders', { sizes: [390, 1280] });
});

// --- Dialogs ---------------------------------------------------------------------------------------
async function dialog(name, open) {
  await step(name, async () => {
    for (const width of widths) {
      await page.setViewportSize({ width, height: heights[width] });
      await go('#/db/bookshop/schema/bookshop/tabelle/books/daten', 1800);
      await open();
      await pause(800);
      await shot(name, { sizes: [width] });
      await page.setViewportSize({ width, height: heights[width] });
      await page.keyboard.press('Escape');
      await pause(300);
      await go('#/', 300);
    }
  });
}
await dialog('50-dialog-insert', () => click('Zeile hinzufügen'));
await dialog('51-dialog-row-selected', () => page.getByRole('checkbox', { name: 'Zeile 1 auswählen' }).check());
await dialog('52-dialog-row-edit', () => click('Zeile 1 bearbeiten'));
await dialog('53-dialog-row-delete', () => click('Zeile 1 löschen'));
await dialog('58-dialog-row-review', async () => {
  await click('Zeile 1 löschen');
  await pause(500);
  await click('Änderung prüfen');
});
await dialog('59-dialog-bulk-delete', async () => {
  await page.getByRole('checkbox', { name: 'Zeile 1 auswählen' }).check();
  await page.getByTestId('bulk-delete').click();
});
await step('buttons-inventory', async () => {
  await go('#/db/bookshop/schema/bookshop/tabelle/books/daten', 2000);
  const names = await page.evaluate(() => [...document.querySelectorAll('button')].map((b) => (b.getAttribute('aria-label') || b.innerText).trim()));
  writeFileSync(`${OUT}/buttons-table.json`, JSON.stringify(names));
});
await step('shortcuts', async () => {
  await go('#/', 800);
  await page.locator('body').click({ position: { x: 5, y: 5 } });
  await page.keyboard.press('Shift+?');
  await pause(600);
  await shot('54-dialog-shortcuts', { sizes: [390, 1280] });
  await page.keyboard.press('Escape');
});
await step('mobile-nav', async () => {
  await page.setViewportSize({ width: 390, height: 844 });
  await go('#/db/bookshop/uebersicht', 1500);
  await click('Navigation öffnen');
  await pause(500);
  await shot('55-nav-open', { sizes: [390], axe: false });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator('aside').getByRole('button', { name: 'Navigation schließen' }).click();
});
await step('keyboard-focus', async () => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await go('#/db/bookshop/uebersicht', 1500);
  for (let i = 0; i < 6; i++) await page.keyboard.press('Tab');
  await page.screenshot({ path: `${OUT}/56-focus__1280__light.png` });
});
await step('zoom-200', async () => {
  // 200 % zoom of a 1280 desktop equals a 640 CSS px viewport.
  await page.setViewportSize({ width: 640, height: 400 });
  for (const [n, hash] of [['data', '#/db/bookshop/schema/bookshop/tabelle/customers/daten'], ['sql', '#/db/bookshop/sql']]) {
    await go(hash, 1800);
    await page.screenshot({ path: `${OUT}/57-zoom200-${n}__640__light.png`, fullPage: true });
    report.push({ file: `57-zoom200-${n}`, ...(await page.evaluate(measure)) });
  }
});

// --- Loading and error states ----------------------------------------------------------------------
const views = [
  ['table', '#/db/bookshop/schema/bookshop/tabelle/customers/daten'],
  ['db-overview', '#/db/bookshop/uebersicht'],
  ['server', '#/server/uebersicht'],
  ['users', '#/server/benutzer'],
  ['export', '#/db/bookshop/export'],
];
for (const [name, hash] of views) {
  await step(`loading-${name}`, async () => {
    await go('#/', 500);
    const held = [];
    await page.route('**/api/**', (route) => held.push(route));
    await go(hash, 900);
    await shot(`60-loading-${name}`, { sizes: [390, 1280], axe: false });
    await page.unroute('**/api/**');
    for (const route of held) await route.continue().catch(() => {});
    await pause(1200);
  });
  await step(`error-${name}`, async () => {
    await go('#/', 500);
    await page.route('**/api/**', (route) => route.abort('connectionfailed'));
    await go(hash, 1500);
    await shot(`61-error-${name}`, { sizes: [390, 1280], axe: false });
    await page.unroute('**/api/**');
  });
}
await step('not-found', async () => {
  await go('#/db/bookshop/tabelle/does_not_exist/daten', 1500);
  await shot('62-table-not-found', { sizes: [390, 1280] });
  await go('#/db/other/uebersicht', 1000);
  await shot('63-other-database', { sizes: [390, 1280] });
});

// --- Empty database --------------------------------------------------------------------------------
await step('empty-database', async () => {
  await fresh();
  await connect('mysql', 'empty_shop');
  for (const tab of ['uebersicht', 'export', 'suche', 'programmobjekte']) {
    await go(`#/db/empty_shop/${tab}`, 2000);
    await shot(`70-emptydb-${tab}`, { sizes: [390, 1280] });
  }
});

// --- SQLite ------------------------------------------------------------------------------------------
await step('sqlite', async () => {
  await fresh();
  await connect('sqlite', 'audit');
  await go('#/db/audit/uebersicht', 2000);
  await shot('80-sqlite-empty-overview', { sizes: [390, 1280] });
  await go('#/server/benutzer', 1500);
  await shot('81-sqlite-users-unavailable', { sizes: [390, 1280] });
});

// --- Missing permission ------------------------------------------------------------------------------
await step('sql-permission', async () => {
  await fresh();
  await connect('mysql', 'bookshop', 'reader', 'readerpw-only');
  await sql('DELETE FROM customers WHERE id = 1');
  await shot('33-sql-permission', { sizes: [390, 1280] });
});

// --- Language switch and English ---------------------------------------------------------------------
await step('settings', async () => {
  await go('#/server/uebersicht', 2000);
  await page.getByRole('heading', { name: /Einstellungen|Darstellung/ }).first().scrollIntoViewIfNeeded();
  await page.screenshot({ path: `${OUT}/90-settings__1280__light.png` });
});

writeFileSync(`${OUT}/report.json`, JSON.stringify({ report, failures }, null, 1));
await browser.close();
console.log(`views=${report.length} failures=${failures.length}`);
console.log(failures.join('\n'));
