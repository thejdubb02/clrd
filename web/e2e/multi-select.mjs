// Select several cards and act on all of them at once.
import assert from 'node:assert/strict';

export async function checkMultiSelect(page, { base, api, get, until, laptop, phone }) {
  const send = async body => (await api(phone, '/api/v1/notifications', { topic: 'pick', ...body })).id;
  const one = await send({ title: 'Pick one', message: 'First body', click: 'https://example.com/one', actions: [{ action: 'view', label: 'Log', url: 'https://example.com/log' }] });
  const two = await send({ title: 'Pick two', message: 'Second body' });
  const three = await send({ title: 'Pick three', message: 'Third body' });
  const state = async id => (await get(laptop, id)).state;
  const card = id => page.locator(`article.card[data-id="${id}"]`);
  const bar = page.locator('[data-pick-bar]');
  const count = n => until(page, n => document.querySelector('[data-pick-count]').textContent === `${n} selected`, n);
  const select = () => page.locator('[data-pick-toggle]').click();
  const gone = id => until(page, id => !document.querySelector(`article.card[data-id="${id}"]`), id);
  const there = id => until(page, id => !!document.querySelector(`article.card[data-id="${id}"]:not(.is-leaving)`), id);

  await page.goto(`${base}/app?topic=pick`);
  await page.evaluate(() => { navigator.clipboard.writeText = async t => { window.copied = t; }; });
  assert.equal(await bar.isVisible(), false);
  await select();
  assert.equal(await page.locator('[data-act=clear-all]').isVisible(), false, 'Clear all steps aside while selecting');

  // A tap picks the card, even on its link; the page does not open it.
  await card(one).locator('.card-title a').click();
  await card(two).locator('[data-pick-box]').click();
  await count(2);
  assert.ok(page.url().endsWith('/app?topic=pick'));
  assert.equal(await card(two).locator('[data-pick-box]').isChecked(), true);

  // Copy: one block in screen order, link buttons kept, selection kept.
  await bar.locator('[data-act=copy]').click();
  assert.equal(await page.evaluate(() => window.copied),
    'Pick two\n\nSecond body\n\n---\n\nPick one\n\nFirst body\nhttps://example.com/one\nLog: https://example.com/log');
  await count(2);

  // Cleared on another device while picked: it drops out of the selection.
  await api(phone, `/api/v1/notifications/${two}/dismiss`);
  await gone(two);
  await count(1);
  await api(phone, `/api/v1/notifications/${two}/reopen`);
  await there(two);
  await count(1);

  // Select all, Clear, Undo.
  await bar.locator('[data-pick-all]').click();
  await count(3);
  await bar.locator('[data-act=dismiss]').click();
  await Promise.all([one, two, three].map(gone));
  assert.equal(await bar.isVisible(), false, 'the bar goes once the action is done');
  for (const id of [one, two, three]) assert.equal(await state(id), 'dismissed');
  await page.locator('[data-toast] button', { hasText: 'Undo' }).click();
  await Promise.all([one, two, three].map(there));

  // Another tab of this browser clears one while our Clear is on its way: Undo puts back only what the bulk Clear did.
  // Meanwhile a new selection starts, and the late reply leaves it alone.
  await page.route('**/api/v1/notifications/clear', async r => {
    assert.equal(await page.evaluate(id => fetch(`/api/v1/notifications/${id}/dismiss`, { method: 'POST' }).then(x => x.status), two), 200);
    await page.keyboard.press('Escape');
    await select();
    await card(three).click();
    await r.continue();
  });
  await select();
  await card(one).click();
  await card(two).click();
  await bar.locator('[data-act=dismiss]').click();
  await page.locator('[data-toast]', { hasText: 'Cleared 1 notification.' }).waitFor();
  await page.unroute('**/api/v1/notifications/clear');
  await count(1);
  // A busy server keeps the Undo on offer.
  await page.route('**/reopen', r => r.fulfill({ status: 503, body: '{}' }), { times: 1 });
  await page.locator('[data-toast] button', { hasText: 'Undo' }).click();
  await page.locator('[data-toast]', { hasText: 'Could not restore 1. Try again.' }).waitFor();
  await page.locator('[data-toast] button', { hasText: 'Undo' }).click();
  await there(one);
  assert.equal(await state(two), 'dismissed', "another tab's clear stays");
  await page.keyboard.press('Escape');
  await api(phone, `/api/v1/notifications/${two}/reopen`);
  await there(two);

  // Ack, then snooze two from the menu, whatever times are set; the third stays.
  await select();
  await card(three).click();
  await page.route('**/ack', async r => { // a card picked while the ack is on its way stays picked
    await card(one).click();
    await r.continue();
  }, { times: 1 });
  await bar.locator('[data-act=ack]').click();
  await until(page, id => document.querySelector(`article.card[data-id="${id}"]`)?.dataset.state === 'acknowledged', three);
  await count(2);
  await page.keyboard.press('Escape');
  await select();
  await card(one).click();
  await card(two).click();
  await bar.locator('summary[aria-label="More snooze times"]').click();
  await bar.locator('[data-act=snooze]:not([data-snooze-main])').first().click();
  await Promise.all([one, two].map(gone));
  assert.equal(await state(three), 'acknowledged');

  // Undo of a clear on the Snoozed page keeps the snooze times.
  await page.goto(`${base}/app/snoozed?topic=pick`);
  const before = (await get(laptop, one)).snooze_until;
  await select();
  await bar.locator('[data-pick-all]').click();
  await bar.locator('[data-act=dismiss]').click();
  await Promise.all([one, two].map(gone));
  await page.locator('[data-toast] button', { hasText: 'Undo' }).click();
  await Promise.all([one, two].map(there));
  assert.equal(new Date((await get(laptop, one)).snooze_until).getTime(), Math.floor(new Date(before) / 1000) * 1000);

  // A closed stack picks every card in it; Escape leaves without acting.
  await api(laptop, '/api/v1/notifications/clear', { topic: 'pick' });
  for (const id of [one, two]) await api(laptop, `/api/v1/notifications/${id}/reopen`);
  await page.evaluate(() => localStorage.setItem('clrd.stack', '1'));
  await page.goto(`${base}/app`);
  await select();
  await page.locator('[data-stack=pick] .card-title').click();
  await count((await page.locator('article.card[data-topic=pick]:not([data-pinned])').count()));
  // A new card rebuilds the stack; focus stays on its checkbox.
  await page.locator('[data-stack=pick] [data-pick-box]').focus();
  const late = await send({ title: 'Pick late', message: 'Late body' });
  await until(page, id => !!document.querySelector(`article.card[data-id="${id}"]`), late);
  assert.ok(await page.evaluate(() => document.activeElement.matches('[data-stack=pick] [data-pick-box]')), 'focus stays on the stack checkbox');
  await api(laptop, `/api/v1/notifications/${late}/dismiss`);
  await until(page, id => !document.querySelector(`article.card[data-id="${id}"]`), late);
  await page.keyboard.press('Escape');
  assert.equal(await bar.isVisible(), false);
  assert.notEqual(await state(one), 'dismissed');

  // Mark and clear through the stack, then Restore from Cleared.
  await select();
  await page.locator('[data-stack=pick] .card-title').click();
  assert.equal(await page.evaluate(id => { // a draft typed in a card's own menu, never saved
    const note = document.querySelector(`article.card[data-id="${id}"] [name=note]`);
    note.value = 'draft';
    return note.defaultValue;
  }, two), '');
  await bar.locator('summary', { hasText: 'Mark' }).click();
  await bar.locator('[value=seen]').click();
  await until(page, () => document.querySelector('[data-pick-bar]').hidden);
  assert.equal((await get(laptop, two)).marks[0].mark, 'seen');
  assert.ok(!(await get(laptop, two)).marks[0].note, 'the draft is not sent');
  await page.evaluate(() => localStorage.removeItem('clrd.stack'));
  await api(laptop, '/api/v1/notifications/clear', { topic: 'pick' });
  await page.goto(`${base}/app/cleared?topic=pick`);
  await select();
  await card(one).click();
  await card(two).click();
  await bar.locator('[data-act=reopen]').click();
  await Promise.all([one, two].map(gone));
  assert.equal(await state(two), 'active');
  await api(laptop, '/api/v1/notifications/clear', { topic: 'pick' });
}
