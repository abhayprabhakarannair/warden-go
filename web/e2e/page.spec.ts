import { connect, createServer, type Socket } from 'node:net';
import { expect, test, type Page } from '@playwright/test';
import type { Agent, Hello } from '../src/lib/types';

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

test('says why a login over http does not last', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByText('https://')).toHaveCount(0);
  await page.addInitScript(() => Object.defineProperty(window, 'isSecureContext', { value: false }));
  await page.reload();
  await expect(page.getByText('https://')).toBeVisible();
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
  await dialog.getByRole('combobox', { name: /^On/ }).selectOption('router'); // not the first
  await dialog.getByRole('combobox', { name: /^Do/ }).selectOption('wake');
  await page.waitForTimeout(2500);
  await expect(dialog.getByRole('combobox', { name: /^On/ })).toHaveValue('router'); // still, after updates
  await expect(dialog.getByRole('combobox', { name: /^Do/ })).toHaveValue('wake');
  await dialog.getByRole('combobox', { name: /^On/ }).selectOption('desktop');
  await dialog.getByRole('combobox', { name: /^Do/ }).selectOption('suspend');
  await dialog.getByRole('combobox', { name: /^When/ }).selectOption('cron');
  await dialog.getByRole('textbox', { name: /^Expression/ }).fill('99 * * * *');
  await dialog.getByLabel('Note').fill('<b>night</b>');
  await dialog.getByRole('button', { name: 'Add' }).click();
  await expect(dialog.getByRole('alert')).toContainText('99');
  await dialog.getByRole('combobox', { name: /^When/ }).selectOption('weekdays');
  await dialog.locator('[name=time]').fill('23:15');
  await dialog.getByRole('button', { name: 'Add' }).click();
  await expect(section.getByText('Weekdays at')).toContainText('<b>night</b>');
  await section.getByRole('button', { name: 'Pause: put desktop to sleep' }).click();
  await expect(section.getByText('paused')).toBeVisible();
  await section.getByRole('button', { name: 'Resume: put desktop to sleep' }).click();
  await expect(section.getByText('paused')).toHaveCount(0);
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
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('No connection to the server');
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

// A home made up here, for what the demo doesn't show. What the page asks for is only written down.
test.describe('a made-up home', () => {
  test.use({ timezoneId: 'Asia/Tokyo' });

  const now = Date.now();
  const agent = (name: string, more: Partial<Agent>): Agent => ({ name, online: true, seen: now, commands: [], modules: {}, ...more });
  const link = (name: string) => ({ name, status: 'online' });
  const home: Hello = {
    user: { name: 'ann', role: 'admin' }, version: '1', now, zone: 'UTC', offset: 0, events: [], commands: [], jobs: [],
    agents: [
      agent('nas', { modules: { system: { data: {}, at: now } } }),
      agent('pc', { commands: [{ name: 'reboot' }, { name: 'shutdown' }, { name: 'suspend' }] }), // and nothing to wake it
      agent('router', {
        online: false, reason: 'lost', modules: {
          links: { data: { active: 'one', links: [link('one'), link('two')], can_route: true }, at: now },
          devices: { data: { devices: [{ ip: '192.0.2.5', name: 'tv', reserved: true }] }, at: now },
        },
      }),
    ],
    alerts: [{ id: 1, key: 'nas/mem', agent: 'nas', severity: 'warning', text: 'nas has little memory left', opened: now, closed: 0, muted: false }],
  };
  let asked: [string, string, unknown][];
  const update = (page: Page, more: Partial<Hello>) => page.evaluate(m => (window as unknown as { update(m: object): void }).update(m), more);

  test.beforeEach(async ({ page }) => {
    asked = [];
    await page.addInitScript(hello => {
      window.EventSource = class extends EventTarget {
        static CLOSED = 2;
        readyState = 1;
        constructor() {
          super();
          const say = (h: object) => this.dispatchEvent(new MessageEvent('hello', { data: JSON.stringify(h) }));
          setTimeout(() => say(hello));
          Object.assign(window, { source: this, update: (more: object) => say({ ...hello, ...more }) });
        }
        close() {}
      } as never;
    }, home);
    await page.route('**/api/**', async route => {
      const r = route.request(), url = new URL(r.url());
      if (r.method() !== 'GET') asked.push([r.method(), url.pathname, r.postDataJSON()]);
      const series = Object.fromEntries(url.searchParams.getAll('metric').map(m => [m, [[now, m.endsWith('two') ? 2e6 : 1e6]]]));
      await route.fulfill({ json: url.pathname === '/api/series' ? { from: now - 1000, to: now, step: 1000, series } : url.pathname === '/api/agents' ? { token: 'wa_x' } : url.pathname.endsWith('/commands') ? { status: 'ok' } : [] });
    });
    await page.goto('/');
  });

  test('names what is wrong, and mutes it', async ({ page }) => {
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('router is not answering. 1 other problem');
    await page.getByRole('button', { name: 'Mute: nas has little memory left' }).click();
    await expect.poll(() => asked).toEqual([['POST', '/api/mutes', { key: 'nas/mem', muted: true }]]);
    asked = [];
    await update(page, { alerts: [{ ...home.alerts[0]!, muted: true }] });
    await page.getByRole('button', { name: 'Unmute: nas has little memory left' }).click();
    await expect.poll(() => asked).toEqual([['POST', '/api/mutes', { key: 'nas/mem', muted: false }]]);
  });

  test('sends the power command that was pressed, after asking', async ({ page }) => {
    await page.locator('summary', { hasText: 'pc' }).click();
    for (const [press, confirm, name] of [['Restart', 'Restart', 'reboot'], ['Shut down', 'Shut down', 'shutdown'], ['Sleep pc', 'Put to sleep', 'suspend']] as const) {
      asked = [];
      await page.getByRole('button', { name: press }).click();
      const dialog = page.getByRole('dialog', { name: `${confirm} pc?` });
      if (name === 'suspend') await expect(dialog.getByText('Nothing here can wake it')).toBeVisible();
      expect(asked).toEqual([]);
      await dialog.getByRole('button', { name: confirm }).click();
      await expect.poll(() => asked).toEqual([['POST', '/api/agents/pc/commands', { name, args: {} }]]);
    }
  });

  test('moves nothing on a router that is gone', async ({ page }) => {
    await page.getByRole('link', { name: 'Devices' }).click();
    await expect(page.getByText('tv')).toBeVisible();
    await expect(page.getByText('As last seen')).toBeVisible();
    await expect(page.getByRole('main').getByRole('button')).toHaveCount(0);
  });

  test('plans something once, at the time of whoever asks', async ({ page }) => {
    await page.goto('/#more');
    await page.getByRole('button', { name: 'Add' }).first().click();
    const dialog = page.getByRole('dialog');
    await dialog.getByRole('combobox', { name: /^When/ }).selectOption('once');
    await dialog.getByLabel('Day and time').fill('2100-01-02T09:30');
    await dialog.getByRole('button', { name: 'Add' }).click();
    await expect.poll(() => asked).toEqual([['POST', '/api/jobs', { agent: 'pc', name: 'reboot', args: {}, note: '', next: Date.UTC(2100, 0, 2, 0, 30) }]]);
  });

  test('gives the agent chosen a new token', async ({ page }) => {
    await page.goto('/#more');
    await page.getByRole('button', { name: 'New token for pc' }).click();
    await page.getByRole('button', { name: 'Replace' }).click();
    await expect(page.getByRole('dialog', { name: 'Token for pc' })).toContainText('wa_x');
    expect(asked).toEqual([['POST', '/api/agents', { name: 'pc' }]]);
  });

  test('draws each link by its own numbers', async ({ page }) => {
    await page.goto('/#charts');
    const chart = page.getByRole('slider', { name: 'Download' });
    await chart.press('End');
    await expect(chart).toHaveAttribute('aria-valuetext', /one 1 Mbit\/s, two 2 Mbit\/s$/);
  });

  test('reloads for a new version', async ({ page }) => {
    await expect(page.getByRole('heading', { name: 'Machines' })).toBeVisible();
    await Promise.all([page.waitForEvent('load'), update(page, { version: '2' })]);
  });

  test('an impatient tap on Waking does not put the PC back to sleep', async ({ page }) => {
    const waker = agent('router', { commands: [{ name: 'wake', args: [{ name: 'machine' }] }], modules: { wake: { data: { machines: [{ name: 'pc', power: 'waking', since: now }] }, at: now } } });
    await expect(page.getByRole('button', { name: 'Sleep pc' })).toBeVisible();
    await update(page, { agents: [agent('pc', { online: false, reason: 'suspend' }), waker] });
    await page.getByRole('button', { name: 'Wake pc' }).click({ force: true });
    await update(page, { agents: [home.agents[1]!, waker] });
    await page.getByRole('button', { name: 'Sleep pc' }).click();
    await page.waitForTimeout(1100);
    expect(asked).toEqual([]);
    await page.getByRole('button', { name: 'Sleep pc' }).click();
    await expect.poll(() => asked).toEqual([['POST', '/api/agents/pc/commands', { name: 'suspend', args: {} }]]);
  });

  test('a problem on a machine without buttons leaves its name readable', async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 800 });
    await update(page, { agents: [agent('router', { modules: { devices: { data: { devices: [] }, error: 'the access point does not answer: connection refused', at: now } } })] });
    await expect(page.getByText('the access point')).toBeVisible();
    expect((await page.locator('summary', { hasText: 'router' }).boundingBox())!.height).toBeLessThan(60);
  });

  test('keeps the links where they are when a device goes back by itself', async ({ page }) => {
    const router = (routes: object) => agent('router', { modules: {
      links: { data: { active: 'one', links: [link('one'), link('two')], can_route: true, routes } as never, at: now },
      devices: { data: { devices: [{ ip: '192.0.2.5', name: 'tv', reserved: true }] }, at: now },
    } });
    await page.goto('/#devices');
    await update(page, { agents: [router({ '192.0.2.5': { link: 'two', active: true } })] });
    await page.getByRole('button', { name: /^tv/ }).click();
    const two = page.getByRole('dialog').getByRole('button', { name: /^two/ }), before = await two.boundingBox();
    await update(page, { agents: [router({})] });
    await expect(page.getByRole('button', { name: 'Back to automatic' })).toBeDisabled();
    expect(await two.boundingBox()).toEqual(before);
    await page.keyboard.press('Escape');
    // A device that is moved keeps the keyboard, though it is in another list then.
    await page.getByRole('button', { name: /^tv/ }).click();
    await two.click();
    await update(page, { agents: [router({ '192.0.2.5': { link: 'two', active: true } })] });
    await expect(page.locator('section', { hasText: 'On two' }).getByRole('button', { name: /^tv/ })).toBeFocused();
  });

  test('stays where it was scrolled to when devices change', async ({ page }) => {
    const router = (signal: number) => agent('router', { modules: {
      links: { data: { active: 'one', links: [link('one')], can_route: true }, at: now },
      devices: { data: { devices: Array.from({ length: 40 }, (_, i) => ({ ip: `192.0.2.${i + 1}`, name: `d${i + 1}`, reserved: true, signal })) }, at: now },
    } });
    await page.goto('/#devices');
    await update(page, { agents: [router(-50)] });
    await page.getByRole('button', { name: /^d1 / }).click();
    await page.keyboard.press('Escape');
    await page.evaluate(() => { (document.activeElement as HTMLElement).blur(); scrollTo(0, 900); });
    const at = await page.evaluate(() => scrollY);
    expect(at).toBeGreaterThan(300);
    for (const signal of [-60, -70]) await update(page, { agents: [router(signal)] });
    await page.waitForTimeout(200);
    expect(await page.evaluate(() => scrollY)).toBe(at);
  });

  test('checks before it says that nobody answers', async ({ page }) => {
    await page.clock.install();
    await page.goto('/#now');
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Machines' })).toBeVisible();
    await page.evaluate(() => { window.EventSource = class extends EventTarget { static CLOSED = 2; readyState = 1; close() {} } as never; });
    await page.clock.runFor(46_000);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Checking…');
    await page.clock.runFor(5000);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('No connection to the server');
  });
});
