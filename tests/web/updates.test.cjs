const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const app = fs.readFileSync(path.resolve(__dirname, '../../web/js/app.js'), 'utf8');
const html = fs.readFileSync(path.resolve(__dirname, '../../web/index.html'), 'utf8');
const code = app.slice(app.indexOf('function initUpdateControls()'), app.indexOf('function initAdminPathControls()'));

function fixture(release, confirm = true) {
  const calls = [];
  const elements = {};
  for (const id of ['check','install','message','notes','current','latest']) {
    assert.ok(html.includes('id="update-' + id + '"'));
    const classes = new Set();
    elements[id] = {dataset:{}, classList:{add:c=>classes.add(c), remove:c=>classes.delete(c), contains:c=>classes.has(c)}};
  }
  const context = {
    document:{documentElement:{lang:'fa'}, getElementById:k=>elements[k.slice(7)]},
    authToken:'', api:p=>'/my-panel'+p, currentConfig:{auth:{totp_enabled:true}},
    confirmAction:async()=>confirm, promptForValue:async opts=>opts.mask?'test-pass':'000123',
    window:{location:{reload:()=>calls.push('reload')}}, setTimeout:f=>f(),
    fetch:async (url,opts)=>{
      calls.push([url, opts.method, opts.body && JSON.parse(opts.body)]);
      const response=opts.method==='POST'?{id:'42'}:
        url.endsWith('?status=1')?{id:'42',phase:'installed'}:release;
      return {ok:true,json:async()=>response};
    }
  };
  vm.runInNewContext(code+'\ninitUpdateControls();',context);
  return {...elements,calls};
}

const available = {available:true,installable:true,current:'v2.8.1',latest:'v2.8.2',url:'https://github.com/jozmoz/HyperDNS/releases/tag/v2.8.2'};

test('panel checks, confirms exact release, sends password and OTP, waits for worker', async()=>{
  const x=fixture(available);
  await x.check.onclick();
  assert.equal(x.latest.textContent, available.latest);
  assert.equal(x.notes.href, available.url);
  assert.equal(x.install.classList.contains('hidden'),false);
  await x.install.onclick();
  assert.deepEqual(x.calls,[
    ['/my-panel/api/settings/updates','GET',undefined],
    ['/my-panel/api/settings/updates','POST',{target:'v2.8.2',current_password:'test-pass',code:'000123'}],
    ['/my-panel/api/settings/updates?status=1','GET',undefined],
    'reload'
  ]);
});

test('cancel, unsupported host and current version never install',async()=>{
  for (const release of [available,{...available,installable:false,reason:'No binary'},{...available,available:false}]) {
    const x=fixture(release,release!==available);
    await x.check.onclick();
    if(release!==available) assert.ok(x.install.classList.contains('hidden'));
    await x.install.onclick();
    assert.equal(x.calls.length,1);
    assert.equal(x.check.disabled,false);
  }
});
