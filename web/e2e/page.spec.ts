import { connect, createServer, type Socket } from 'node:net';
import { expect, test, type Page } from '@playwright/test';

const errors: string[] = [];

async function login(page: Page, name: 'demo' | 'guest', at = '/') {
  await page.goto(at);
  await page.getByLabel('Name').fill(name);
  await page.getByLabel('Password').fill(process.env[`${name.toUpperCase()}_PASSWORD`]!);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByRole('heading', { name: 'Machines' })).toBeVisible();
}

test.beforeEach(({ page }) => {
  errors.length = 0;
  page.on('pageerror', e => errors.push(`${e}`));
  // Also what the Content-Security-Policy blocks. A refused request is not an error of the page.
  page.on('console', m => { if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text()); });
});
test.afterEach(() => { expect(errors).toEqual([]); });

test('a wrong password says so and keeps the name', async ({ page }) => {
  await page.goto('/');
  await page.getByLabel('Name').fill('demo');
  await page.getByLabel('Password').fill('wrong');
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByRole('alert')).toHaveText('Wrong name or password.');
  await expect(page.getByLabel('Name')).toHaveValue('demo');
});

test('someone who may only look gets no buttons that do something', async ({ page }) => {
  await login(page, 'guest');
  await expect(page.getByRole('main').getByRole('button')).toHaveCount(0);
  await page.getByRole('link', { name: 'Devices' }).click();
  await expect(page.getByText('tv-box')).toBeVisible();
  await expect(page.getByRole('main').getByRole('button')).toHaveCount(0);
  await page.getByRole('link', { name: 'More' }).click();
  await expect(page.getByRole('main').getByRole('button')).toHaveText(['Log out']);
});

test('moves a device, and back', async ({ page }) => {
  await login(page, 'demo');
  await page.getByRole('link', { name: 'Devices' }).click();
  await page.getByRole('button', { name: /laptop/ }).click();
  const dialog = page.getByRole('dialog', { name: 'laptop' });
  await expect(dialog.getByLabel('2 hours')).toBeFocused();
  await page.keyboard.press('Enter'); // chooses nothing
  await expect(dialog).toBeVisible();
  await dialog.getByLabel('1 hour').check();
  await page.waitForTimeout(2500); // updates come in
  await expect(dialog.getByLabel('1 hour')).toBeChecked();
  await dialog.getByRole('button', { name: /^lte/ }).click();
  await expect(page.getByText('Laptop over lte for 1 h')).toBeVisible();
  await expect(page.locator('section', { hasText: 'On lte' }).getByRole('button', { name: /laptop.*until/ })).toBeVisible();

  await page.getByRole('link', { name: 'More' }).click();
  await expect(page.getByText('Laptop back to automatic')).toBeVisible();
  await page.getByRole('link', { name: 'Now', exact: true }).click();
  await page.getByRole('button', { name: 'laptop back to automatic' }).click();
  await expect(page.getByRole('button', { name: 'laptop → lte · 1 h' })).toBeVisible(); // offered again
  await page.getByRole('button', { name: 'Undo' }).click();
  await expect(page.getByRole('button', { name: 'laptop back to automatic' })).toBeVisible();
});

test('puts a PC to sleep and wakes it', async ({ page }) => {
  await login(page, 'demo');
  await page.getByRole('button', { name: 'Sleep desktop' }).click();
  await expect(page.getByRole('button', { name: 'Wake desktop' })).toBeFocused({ timeout: 15_000 }); // still where it was pressed
  await page.getByRole('button', { name: 'Wake desktop' }).click();
  await expect(page.getByRole('button', { name: 'Sleep desktop' })).toBeVisible({ timeout: 20_000 });
});

test('plans a command', async ({ page }) => {
  await login(page, 'demo');
  await page.goto('/#more');
  const section = page.locator('section', { has: page.getByRole('heading', { name: 'Schedule' }) });
  await section.getByRole('button', { name: 'Add' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('combobox', { name: /^On/ }).selectOption('desktop');
  await dialog.getByRole('combobox', { name: /^Do/ }).selectOption('suspend');
  await dialog.getByRole('combobox', { name: /^When/ }).selectOption('cron');
  await dialog.getByRole('textbox', { name: /^Expression/ }).fill('99 * * * *');
  await dialog.getByLabel('Note').fill('<b>night</b>');
  await dialog.getByRole('button', { name: 'Add' }).click();
  await expect(dialog.getByRole('alert')).toContainText('99');
  await dialog.getByRole('combobox', { name: /^When/ }).selectOption('weekdays');
  await dialog.locator('[name=time]').fill('23:15');
  await page.waitForTimeout(2500);
  await expect(dialog.getByRole('combobox', { name: /^On/ })).toHaveValue('desktop'); // still, after updates
  await dialog.getByRole('button', { name: 'Add' }).click();
  await expect(section.getByText('Weekdays at')).toContainText('<b>night</b>');
  await section.getByRole('button', { name: 'Pause: put desktop to sleep' }).click();
  await expect(section.getByText('paused')).toBeVisible();
  await section.getByRole('button', { name: 'Delete: put desktop to sleep' }).click();
  await dialog.getByRole('button', { name: 'Delete' }).click();
  await expect(section.getByText('Weekdays at')).toHaveCount(0);
});

test('adds an agent and removes it', async ({ page }) => {
  await login(page, 'demo');
  await page.goto('/#more');
  await page.locator('section', { has: page.getByRole('heading', { name: 'Agents' }) }).getByRole('button', { name: 'Add' }).click();
  await page.getByLabel('Name').fill('nas');
  await page.getByRole('button', { name: 'Create token' }).click();
  const token = page.getByRole('dialog', { name: 'Token for nas' });
  await expect(token.getByText(/^wa_/)).toBeVisible();
  await page.keyboard.press('Escape'); // it is shown only once, so nothing but its button closes it
  await page.goBack();
  await expect(token).toBeVisible();
  await token.getByRole('button', { name: 'Close' }).click();
  await page.goto('/#more');
  await page.getByRole('button', { name: 'Remove nas' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await expect(page.getByRole('button', { name: 'Remove nas' })).toHaveCount(0);
});

test('charts can be read by pointer, keys and as a table', async ({ page }) => {
  await login(page, 'demo');
  await page.getByRole('link', { name: 'Charts' }).click();
  const chart = page.getByRole('slider', { name: 'Download' });
  await chart.hover();
  await expect(chart).toHaveAttribute('aria-valuetext', /fiber .*bit\/s, /);
  await page.mouse.move(0, 0);
  await expect(chart).toHaveAttribute('aria-valuetext', /Arrow keys/);
  await chart.press('End');
  await expect(chart).toHaveAttribute('aria-valuetext', /fiber /);
  await page.getByRole('button', { name: 'Table: Download' }).click();
  await expect(page.getByRole('region', { name: 'Download' }).getByRole('row').nth(100)).toBeAttached();
  await page.getByRole('button', { name: 'Week' }).click();
  await expect(page.getByRole('region', { name: 'Download' }).getByText('Averages over')).toBeVisible();
});

test('says when it is cut off, and comes back by itself', async ({ page }) => {
  // The page comes through a wire that can be cut.
  const ends = new Set<Socket>();
  let cut = false;
  const wire = createServer(near => {
    if (cut) return near.destroy();
    const far = connect(8098, '127.0.0.1');
    for (const s of [near, far]) ends.add(s.on('error', () => {}));
    near.pipe(far).pipe(near);
  }).listen(8097, '127.0.0.1');
  await login(page, 'demo', 'http://127.0.0.1:8097/');
  cut = true;
  for (const s of ends) s.destroy();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('No connection to the control plane');
  await expect(page.getByRole('button', { name: 'Sleep desktop' })).toHaveCount(0);
  cut = false;
  await expect(page.getByRole('button', { name: 'Sleep desktop' })).toBeVisible({ timeout: 15_000 });
  wire.close();
});

test('a session that ended asks to log in again', async ({ page, context }) => {
  await login(page, 'demo');
  await context.clearCookies();
  await page.getByRole('link', { name: 'Charts' }).click();
  await expect(page.getByText('Your session has ended')).toBeVisible();
});

for (const [name, width] of [['desktop', 1280], ['phone', 360]] as const) {
  test(`no page is wider than a ${name}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    await login(page, 'demo');
    for (const at of ['now', 'devices', 'charts', 'activity', 'more']) {
      await page.goto(`/#${at}`);
      await page.waitForTimeout(300);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), at).toBeLessThanOrEqual(0);
    }
  });
}
