import assert from 'node:assert/strict';

export async function checkCommandPalette(page) {
  // The command combobox exposes one active result without moving text focus.
  await page.getByRole('button', { name: 'Commands' }).press('Enter');
  const commandDialog = page.getByRole('dialog', { name: 'Commands' });
  const commandInput = commandDialog.getByRole('combobox', { name: 'Find a command or topic' });
  const assertCommand = async name => {
    const option = commandDialog.getByRole('option', { name, exact: true, selected: true });
    assert.equal(await option.count(), 1);
    assert.equal(await commandInput.getAttribute('aria-activedescendant'), await option.getAttribute('id'));
    assert.equal(await commandInput.evaluate(input => input === document.activeElement), true);
  };
  await assertCommand('Clear');
  await page.keyboard.press('ArrowDown');
  await assertCommand('Acknowledge');
  await commandInput.fill('clear');
  await commandInput.press('End');
  await assertCommand('Cleared');
  await commandInput.press('Home');
  await assertCommand('Clear');
  await commandInput.fill('no-such-command');
  assert.equal(await commandDialog.getByRole('status').textContent(), 'No command matches.');
  assert.equal(await commandInput.getAttribute('aria-activedescendant'), null);
  assert.equal(await commandInput.getAttribute('aria-expanded'), 'false');
  await commandInput.fill('find');
  await assertCommand('Search');
  await page.keyboard.press('Enter');
  await page.locator('#q:focus').waitFor();
  assert.equal(await commandDialog.isVisible(), false);
  await page.locator('#q').blur();
}

export async function checkShortcutSwitch(sp, base) {
  // #963: the saved switch controls page-wide keystrokes in other open
  // inboxes, while modified shortcuts and regular controls still work.
  const shortcutSwitch = sp.getByRole('switch', { name: 'Single-character shortcuts' });
  assert.ok(await shortcutSwitch.isChecked(), 'single-character shortcuts must default to on');
  const keyPage = await sp.context().newPage();
  await keyPage.goto(base + '/app');
  await keyPage.keyboard.press('/');
  await keyPage.locator('#q:focus').waitFor();
  await keyPage.locator('#q').blur();
  await keyPage.keyboard.press('Control+k');
  const paletteHint = keyPage.getByRole('listbox').getByRole('option', { name: 'Search', exact: true }).locator('[data-shortcut]');
  await paletteHint.waitFor({ state: 'visible' });
  await shortcutSwitch.uncheck();
  await keyPage.locator('[data-no-single-key]').waitFor({ state: 'attached' });
  assert.equal(await paletteHint.count(), 1, 'the Search option stays available without its hint');
  await paletteHint.waitFor({ state: 'hidden' });
  await keyPage.reload();
  await keyPage.locator('[data-no-single-key]').waitFor({ state: 'attached' });
  await keyPage.keyboard.press('/');
  assert.equal(await keyPage.locator('#q:focus').count(), 0);
  await keyPage.keyboard.press('g');
  await keyPage.keyboard.press(',');
  assert.equal(new URL(keyPage.url()).pathname, '/app');
  await keyPage.keyboard.press('Control+k');
  await keyPage.locator('#palette[open] #palette-input:focus').waitFor();
  assert.equal(await paletteHint.count(), 1);
  await paletteHint.waitFor({ state: 'hidden' });
  await keyPage.keyboard.press('Escape');
  await keyPage.getByRole('button', { name: 'Commands' }).press('Enter');
  await keyPage.locator('#palette[open] #palette-input:focus').waitFor();
  await keyPage.keyboard.press('Escape');
  assert.equal((await sp.request.put(base + '/api/v1/settings', { data: { single_key_shortcuts: true } })).status(), 200);
  await keyPage.locator('[data-no-single-key]').waitFor({ state: 'detached' });
  await sp.locator('[data-single-key-shortcuts]:checked').waitFor();
  await keyPage.close();
}
