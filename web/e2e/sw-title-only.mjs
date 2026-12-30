// Runtime tests for web/static/sw.js and web/static/inbox.js title-only behavior (#1053).
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

function runWorker(src) {
  const listeners = {};
  const shown = [];
  const opened = [];
  let fetched = 0;
  const ctx = {
    URL,
    encodeURIComponent,
    location: new URL('https://clrd.example/static/sw.js'),
    clients: { matchAll: async () => [], openWindow: async u => { opened.push(u); } },
    fetch: async () => {
      fetched++;
      return { ok: true, json: async () => ({ title: 'Fetched', message: 'secret' }) };
    },
    addEventListener: (k, fn) => { listeners[k] = fn; },
    registration: { showNotification: async (title, opts) => { shown.push({ title, ...opts }); } },
  };
  ctx.self = ctx;
  vm.runInNewContext(src, ctx);
  return {
    shown,
    opened,
    fetched: () => fetched,
    fire: async payload => {
      let pending;
      listeners.push({ data: { json: () => payload }, waitUntil: p => { pending = p; } });
      await pending;
    },
    click: async alert => {
      let pending;
      listeners.notificationclick({ notification: alert, waitUntil: p => { pending = p; } });
      await pending;
    },
  };
}

// 1. New worker behavior + pre-upgrade worker compatibility for untitled and oversized pushes.
const swSrc = fs.readFileSync(new URL('../static/sw.js', import.meta.url), 'utf8');
const w = runWorker(swSrc);
await w.fire({ id: '1', topic: 'alerts', title: 'Disk full', title_only: true });
await w.fire({ id: '2', topic: 'alerts', title: 'alerts', title_only: true });
await w.fire({ id: '3', topic: 'alerts', title: 'é'.repeat(200), title_only: true });
await w.fire({ id: '4', topic: 'alerts', title: 'Normal', message: 'body' });

assert.deepEqual(
  w.shown.map(s => [s.title, s.body, s.tag, s.data.topic, s.data.title_only]),
  [
    ['Disk full', 'alerts', '1', 'alerts', true],
    ['alerts', '', '2', 'alerts', true],
    ['é'.repeat(200), 'alerts', '3', 'alerts', true],
    ['Normal', 'body', '4', 'alerts', false],
  ],
);
assert.equal(w.fetched(), 0, 'new worker must never fetch body for title_only');

const oldWorker = `
self.addEventListener('push', e => e.waitUntil((async () => {
  let d = e.data.json();
  if (d.id && !d.title && !d.message) {
    const r = await fetch('../api/v1/notifications/' + d.id);
    if (r.ok) d = { ...(await r.json()), ...d };
  }
  await self.registration.showNotification(d.title || d.topic || 'clrd', { body: d.message || '' });
})()));
`;
const old = runWorker(oldWorker);
await old.fire({ id: '1', topic: 'alerts', title: 'Disk full', title_only: true });
await old.fire({ id: '2', topic: 'alerts', title: 'alerts', title_only: true });
await old.fire({ id: '3', topic: 'alerts', title: 'é'.repeat(200), title_only: true });
assert.equal(old.fetched(), 0, 'pre-upgrade worker must not fetch body for untitled or oversized title_only push');
assert.deepEqual(
  old.shown.map(s => [s.title, s.body]),
  [['Disk full', ''], ['alerts', ''], ['é'.repeat(200), '']],
);

// 2. Drive the actual shipped web/static/inbox.js in a minimal DOM/WS/SW harness.
const inboxSrc = fs.readFileSync(new URL('../static/inbox.js', import.meta.url), 'utf8');

function mountInbox({ ttitle = '', alerts = [], onFetch }) {
  const mkEl = (extra = {}) => {
    const ls = {};
    return {
      dataset: {},
      classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
      style: {},
      elements: [],
      textContent: '',
      value: '',
      type: '',
      checked: false,
      defaultChecked: false,
      disabled: false,
      hidden: false,
      isConnected: true,
      addEventListener(ev, fn) { (ls[ev] ||= []).push(fn); },
      dispatch(ev, target) { (ls[ev] || []).forEach(fn => fn({ target, preventDefault() {} })); },
      querySelector: () => null,
      querySelectorAll: () => [],
      closest: () => null,
      matches: () => false,
      getAttribute: () => null,
      getAttributeNames: () => [],
      hasAttribute: () => false,
      setAttribute() {},
      removeAttribute() {},
      ...extra,
    };
  };

  const swStatus = mkEl();
  const swInput = mkEl({ type: 'checkbox', dataset: { titleOnlyTopic: 'secrets' }, checked: false, defaultChecked: false, disabled: false });
  const titleOnlyForm = mkEl({
    elements: [swInput],
    querySelector: sel => (sel === '[role=status]' ? swStatus : null),
    querySelectorAll: sel => (sel === '[role=status]' ? [swStatus] : []),
  });
  swInput.form = titleOnlyForm;
  const shell = mkEl({
    dataset: {
      view: 'settings',
      seq: '1',
      epoch: 'e1',
      me: 'web',
      meId: 'dev1',
      ver: '0.2.0',
      snooze: '1h,1h,4h',
      fmt: 'true,true,true,false',
      tprev: '',
      ttitle,
      keep: '30',
      tkeep: '',
      sound: 'default',
      swipeStart: 'clear snooze ',
      swipeEnd: 'ack ',
    },
  });

  const bySel = {
    '[data-inbox]': shell,
    '#sync': mkEl(),
    '[data-conn]': mkEl(),
    '[data-offline]': mkEl(),
    '[data-title-only-settings]': titleOnlyForm,
    '[data-title-only-status]': swStatus,
  };
  const timeline = [];
  const replaced = [];
  // Keep live alert list updated when showNotification replaces by tag, like a real browser.
  const currentAlerts = [...alerts];
  let reloads = 0;
  let activeWs = null;

  const reg = {
    getNotifications: async () => currentAlerts.slice(),
    showNotification: async (title, opts) => {
      timeline.push(`showNotification:${opts.tag}`);
      replaced.push({ title, ...opts });
      const idx = currentAlerts.findIndex(a => a.tag === opts.tag);
      const next = { tag: opts.tag, title, body: opts.body, data: opts.data, close() {} };
      if (idx >= 0) currentAlerts[idx] = next;
      else currentAlerts.push(next);
    },
  };

  class FakeWS {
    constructor() { activeWs = this; }
    close() {}
    send() {}
  }

  const doc = {
    documentElement: mkEl(),
    body: mkEl(),
    title: 'clrd',
    visibilityState: 'visible',
    hidden: false,
    querySelector: sel => bySel[sel] || null,
    querySelectorAll: sel => {
      if (sel === '[data-settings-group] form') return [titleOnlyForm];
      if (sel.includes('[data-title-only-settings]')) return [titleOnlyForm];
      return [];
    },
    addEventListener() {},
    getElementById: () => null,
    createElement: () => mkEl(),
  };

  const ctx = {
    URL,
    URLSearchParams,
    encodeURIComponent,
    Set,
    Map,
    Promise,
    JSON,
    Object,
    Array,
    Math,
    Date,
    RegExp,
    Error,
    setTimeout: (fn, ms) => { const t = setTimeout(fn, ms); t.unref(); return t; },
    clearTimeout,
    setInterval: () => 0,
    clearInterval() {},
    requestAnimationFrame: fn => fn(),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    document: doc,
    location: {
      protocol: 'https:',
      host: 'clrd.example',
      origin: 'https://clrd.example',
      pathname: '/app/settings',
      href: 'https://clrd.example/app/settings',
      search: '',
      hash: '',
      reload: () => { timeline.push('reload'); reloads++; },
    },
    history: { replaceState() {} },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    navigator: {
      serviceWorker: {
        register: async () => reg,
        getRegistration: async () => reg,
        addEventListener() {},
      },
    },
    Notification: { permission: 'granted' },
    clrdPalette: { initial: {}, bindAppearance: () => ({ sync() {} }), show() {} },
    WebSocket: FakeWS,
    fetch: (url, opts) => onFetch(url, opts),
    addEventListener() {},
    console,
  };
  ctx.window = ctx;
  ctx.self = ctx;
  vm.runInNewContext(inboxSrc, ctx);
  return {
    shell,
    swInput,
    swStatus,
    titleOnlyForm,
    timeline,
    replaced,
    reloads: () => reloads,
    ws: () => activeWs,
  };
}

const settingsFrame = topic_title_only => JSON.stringify({
  type: 'settings',
  settings: {
    render_formatting: true,
    autolink: true,
    favicons: true,
    link_previews: false,
    topic_previews: {},
    topic_title_only,
  },
});

const fullBodyAlert = (id = 'n1', topic = 'secrets', title = 'Deploy') => ({
  tag: id,
  title,
  body: 'secret body',
  data: { id, seq: 1, topic, title_only: false },
  close() {},
});

const notifResp = (id, topic, title) => ({
  ok: true,
  status: 200,
  json: async () => ({ id, topic, title, message: 'secret body', state: 'active', seq: 1 }),
});

// 2a. Matching a + a-b settings frame must NOT reload the page.
{
  const m = mountInbox({
    ttitle: 'a;a-b;',
    onFetch: async () => ({ ok: true, status: 200, json: async () => ({}) }),
  });
  m.ws().onmessage({ data: settingsFrame({ 'a-b': true, a: true }) });
  await new Promise(r => setTimeout(r, 10));
  assert.equal(m.reloads(), 0, 'matching a and a-b settings frame must not reload');
}

// 2b. Local toggle locks switch while PUT is pending, redacts displayed full-body alert,
// and saves in place; clicking the replaced alert still opens the inbox.
{
  let resolvePut;
  const puts = [];
  const m = mountInbox({
    ttitle: '',
    alerts: [fullBodyAlert('n1', 'secrets', 'Deploy')],
    onFetch: async (url, opts = {}) => {
      if (url === '/api/v1/settings' && opts.method === 'PUT') {
        puts.push(JSON.parse(opts.body));
        return new Promise(ok => {
          resolvePut = () => ok({
            ok: true,
            status: 200,
            json: async () => ({
              render_formatting: true,
              autolink: true,
              favicons: true,
              link_previews: false,
              topic_previews: {},
              topic_title_only: { secrets: true },
            }),
          });
        });
      }
      if (url === '/api/v1/notifications/n1') return notifResp('n1', 'secrets', 'Deploy');
      return { ok: true, status: 200, json: async () => ({}) };
    },
  });

  m.swInput.checked = true;
  m.titleOnlyForm.dispatch('change', m.swInput);
  assert.equal(m.swInput.disabled, true, 'title-only switch must lock while PUT is pending');
  assert.equal(puts.length, 1);
  if (!m.swInput.disabled) m.titleOnlyForm.dispatch('change', m.swInput);
  assert.equal(puts.length, 1, 'no second PUT while first is pending');

  resolvePut();
  await new Promise(r => setTimeout(r, 20));
  assert.equal(m.replaced.length, 1, 'displayed full-body alert must be replaced');
  assert.equal(m.replaced[0].title, 'Deploy');
  assert.equal(m.replaced[0].body, 'secrets');
  assert.equal(m.replaced[0].silent, true);
  assert.equal(m.replaced[0].data.title_only, true);
  assert.equal(m.swInput.disabled, false, 'switch unlocks after save');
  assert.equal(m.swStatus.textContent, 'Saved.');
  assert.equal(m.shell.dataset.ttitle, 'secrets;');

  // Clicking the replaced alert in sw.js still opens the full message in the inbox.
  let closed = false;
  await w.click({ close: () => { closed = true; }, data: m.replaced[0].data });
  assert.equal(closed, true);
  assert.deepEqual(w.opened, ['https://clrd.example/app']);
}

// 2c. Regression test (#1053 review finding): when a second settings frame enables another
// topic while the first reload is pending, EVERY displayed full-body alert must be replaced
// before the page reloads.
{
  let releaseN1;
  let releaseN2Second;
  let n1Calls = 0;
  let n2Calls = 0;
  const m = mountInbox({
    ttitle: '',
    alerts: [
      fullBodyAlert('n1', 'secrets', 'Deploy'),
      fullBodyAlert('n2', 'billing', 'Invoice'),
    ],
    onFetch: async url => {
      if (url === '/api/v1/notifications/n1') {
        n1Calls++;
        if (n1Calls === 1) {
          return new Promise(ok => { releaseN1 = () => ok(notifResp('n1', 'secrets', 'Deploy')); });
        }
        return notifResp('n1', 'secrets', 'Deploy');
      }
      if (url === '/api/v1/notifications/n2') {
        n2Calls++;
        if (n2Calls === 1) {
          // First sync sees n2 before billing is enabled, so n2 is NOT replaced in the first pass.
          return notifResp('n2', 'billing', 'Invoice');
        }
        return new Promise(ok => { releaseN2Second = () => ok(notifResp('n2', 'billing', 'Invoice')); });
      }
      return { ok: true, status: 200, json: async () => ({}) };
    },
  });

  // Frame 1 enables secrets: starts first alertSync and defers reload.
  m.ws().onmessage({ data: settingsFrame({ secrets: true }) });
  await new Promise(r => setTimeout(r, 10));
  assert.equal(n2Calls, 1, 'first pass checked n2 while billing was still off');
  assert.equal(m.reloads(), 0);

  // Frame 2 enables billing while frame 1's lookup (n1) is still pending.
  m.ws().onmessage({ data: settingsFrame({ secrets: true, billing: true }) });
  await new Promise(r => setTimeout(r, 10));
  assert.equal(m.reloads(), 0, 'second settings frame must not reload while first sync is pending');

  // Release n1 so first pass completes; second pass for billing starts and must STILL hold off reload!
  releaseN1();
  await new Promise(r => setTimeout(r, 15));
  assert.equal(m.reloads(), 0, 'first pass completing must NOT reload while second pass for billing is pending');
  assert.equal(n2Calls, 2, 'second pass must check remaining full-body alert n2');

  // Release n2 in second pass: n2 is replaced, and ONLY THEN does reload run.
  releaseN2Second();
  await new Promise(r => setTimeout(r, 15));
  assert.equal(m.replaced.length, 2, 'both full-body alerts must be replaced before reload');
  assert.deepEqual(
    m.replaced.map(r => [r.tag, r.title, r.body, r.data.title_only]),
    [
      ['n1', 'Deploy', 'secrets', true],
      ['n2', 'Invoice', 'billing', true],
    ],
  );
  assert.deepEqual(
    m.timeline,
    ['showNotification:n1', 'showNotification:n2', 'reload'],
    'every displayed full-body alert must be replaced before reload',
  );
  assert.equal(m.reloads(), 1);
}

console.log('sw-title-only ok');
