import assert from 'node:assert/strict';

export async function checkAppearance(sp, base, admin) {
  // Appearance (#583): a saved choice beats the device, at once and on every page, before
  // first paint; System follows the device again.
  const dark = () => sp.evaluate(() => document.documentElement.classList.contains('dark'));
  const status = sp.locator('[data-appearance-status]');
  const select = async value => {
    await sp.getByLabel('Light or dark').selectOption(value);
    await status.filter({ hasText: 'Appearance saved.' }).waitFor({ state: 'visible' });
  };
  await sp.emulateMedia({ colorScheme: 'light' });
  // An existing local preference still works until the server has a choice.
  await sp.evaluate(() => localStorage.setItem('clrd.theme', 'dark'));
  await sp.reload();
  assert.ok(await dark(), "upgrade lost the browser's existing appearance");
  await sp.evaluate(() => localStorage.removeItem('clrd.theme'));
  await sp.reload();
  assert.equal(await dark(), false, 'System did not default to the current light device');
  await select('dark');
  assert.ok(await dark(), 'Dark did not apply at once');
  assert.equal(await sp.evaluate(() => getComputedStyle(document.body).backgroundColor), 'rgb(15, 17, 20)', 'Dark set the class but not the colors');
  await sp.addInitScript(() => new MutationObserver((_, o) => {
    if (document.body) { window.darkAtBody = document.documentElement.classList.contains('dark'); o.disconnect(); }
  }).observe(document, { childList: true, subtree: true }));
  for (const path of ['/', '/docs/spec', '/app/settings#appearance']) {
    await sp.goto(base + path);
    assert.equal(await sp.evaluate(() => window.darkAtBody), true, `${path} painted light before going dark`);
  }
  assert.equal(await sp.getByLabel('Light or dark').inputValue(), 'dark', 'the saved choice did not show');
  await sp.emulateMedia({ colorScheme: 'dark' });
  await select('light');
  assert.equal(await dark(), false, 'Light lost to a dark device');
  await select('system');
  assert.ok(await dark(), 'System did not follow a dark device');
  await sp.emulateMedia({ colorScheme: 'light' });
  // The device change arrives as an event, so poll for it (#714).
  await sp.locator('html:not(.dark)').waitFor();
  const device = await sp.locator('[data-me-id]').getAttribute('data-me-id');
  const target = base + '/api/v1/devices/' + device;
  const r = await sp.request.put(target, { data: { appearance: 'dark' }, headers: { Authorization: 'Bearer ' + admin } });
  assert.equal(r.status(), 200);
  await sp.locator('html.dark').waitFor();
  assert.equal(await sp.getByLabel('Light or dark').inputValue(), 'dark');
  await sp.evaluate(() => localStorage.setItem('clrd.theme', 'light'));
  await sp.reload();
  assert.equal(await sp.evaluate(() => window.darkAtBody), true, 'API choice applied after first paint');
  await sp.route('**/api/v1/devices/this', route => route.fulfill({ status: 503 }));
  await sp.getByLabel('Light or dark').selectOption('light');
  await status.filter({ hasText: 'Could not save appearance' }).waitFor({ state: 'visible' });
  assert.ok(await dark(), 'a rejected save changed the saved mode');
  await sp.unroute('**/api/v1/devices/this');
  await select('system');
}
