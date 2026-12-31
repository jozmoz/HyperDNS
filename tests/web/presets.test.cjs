const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const read = file => fs.readFileSync(path.resolve(__dirname, '../..', file), 'utf8');
const js = read('web/js/app.js');
const html = read('web/index.html');
const {rules} = JSON.parse(read('config.example.json'));

function snippet(start, end) {
  const a = js.indexOf(start);
  const b = js.indexOf(end, a);
  assert.ok(a >= 0 && b > a, start);
  return js.slice(a, b);
}

function dashboard() {
  const controls = new Map();
  const posts = [];
  const notices = [];
  const context = {
    currentConfig: {rules: structuredClone(rules)},
    api: s => s, authToken: 'test',
    showToast: (_, type) => notices.push(type),
    fetch: async (url, {body}) => {
      posts.push({url, rules: JSON.parse(body)});
      return {ok: true};
    },
    document: {getElementById(id) {
      if (!html.includes('id="' + id + '"')) return null;
      if (!controls.has(id)) controls.set(id, {id, checked: false});
      return controls.get(id);
    }},
  };
  const code = [
    snippet('function fallbackDohURL(', 'function renderList('),
    snippet('let ruleSaveQueue', 'let currentCustomPolicies'),
    js.split('\n').find(line => line.includes('for (const el of presetInputs()) el.onchange')),
    '({presetKeys, fallbackDohURL})'
  ].join('\n');
  const exports = vm.runInNewContext(code, context);
  return {...exports, context, controls, posts, notices};
}

test('every configured switch is wired to the dashboard and posts its own key', async () => {
  const {presetKeys, controls, posts} = dashboard();
  const expected = Object.keys(rules).filter(k => k.startsWith('enable_')).sort();
  assert.deepEqual(Object.values(presetKeys).sort(), expected);
  assert.equal(controls.size, expected.length);
  for (const [id, input] of controls) {
    input.checked = true;
    await input.onchange();
    assert.equal(posts.at(-1).url, '/api/config/rules');
    assert.equal(posts.at(-1).rules[presetKeys[id]], true);
    input.checked = false;
  }
});

test('rapid edits preserve click order and independent snapshots', async () => {
  const {controls, context, posts, notices} = dashboard();
  const el = controls.get('preset-google');
  el.checked = true;
  const a = el.onchange();
  el.checked = false;
  context.currentConfig.rules.custom_direct.push('keep.example');
  const b = el.onchange();
  await Promise.all([a, b]);
  assert.deepEqual(posts.map(p => p.rules.enable_google), [true, false]);
  assert.deepEqual(posts.map(p => p.rules.custom_direct), [[], ['keep.example']]);
  assert.equal(context.currentConfig.rules.enable_google, false);
  assert.deepEqual(notices, ['success', 'success']);
});

test('DoH fallback handles dedicated domains, IPv6 and standard TLS port', () => {
  const {fallbackDohURL} = dashboard();
  assert.equal(fallbackDohURL({server: {public_ip: '2001:db8::1'}}), 'https://[2001:db8::1]:9443/dns-query');
  assert.equal(fallbackDohURL({tls: {domain: 'panel.test', dot_domain: 'dns.test'}, dns: {doh_port: 443}}), 'https://dns.test/dns-query');
  assert.equal(fallbackDohURL({}), '—');
});
