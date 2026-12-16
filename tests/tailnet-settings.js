const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const page = fs.readFileSync(path.join(__dirname, '../vm-go/network_plan.html'), 'utf8');
assert.doesNotThrow(() => new Function(page.split('<script>')[1].split('</script>')[0]));
const start = page.indexOf('function showTailnet(state) {');
const end = page.indexOf('const tailnetAction', start);
assert.ok(start >= 0 && end > start);
const elements = {};
const get = id => elements[id] ||= {};
const show = new Function('$', `${page.slice(start, end)}; return showTailnet;`)(get);
const visible = id => !get(id).hidden;
const base = {enabled: false, state: 'disabled', exit: true, name: 'node', ips: ['100.64.0.1'], loginAvailable: true};

const toggle = () => {};
get('tailnetExitNote').classList = {toggle};
show(base);
assert.equal(visible('tailnetDetails'), false);
assert.equal(visible('tailnetExitRow'), false);
assert.equal(visible('tailnetLogout'), false);
show({...base, savedLogin: true});
assert.equal(visible('tailnetLogout'), true);
show({...base, state: 'logout_pending', savedLogin: true});
assert.equal(get('tailnetState').textContent, '等待子电脑开机退出登录');
show({...base, enabled: true, state: 'login_required'});
assert.equal(visible('tailnetLogin'), true);
assert.equal(visible('tailnetExitRow'), false);
assert.equal(visible('tailnetDetails'), false);
show({...base, enabled: true, state: 'connected'});
for (const id of ['tailnetExitRow', 'tailnetDetails', 'tailnetNameRow', 'tailnetIPsRow']) assert.equal(visible(id), true, id);
assert.equal(visible('tailnetLogout'), false);
show({...base, enabled: true, state: 'connected', waitingApproval: true});
assert.match(get('tailnetExitNote').textContent, /等待管理员/);
show(base);
assert.equal(get('tailnetJoin').checked, false);
assert.equal(visible('tailnetLogin'), false);
assert.match(page, /if \(id === 'link'\) sendSetting\(\{op:'get-tailnet'\}\)/);
assert.match(page, /if \(!\$\('page-link'\)\.hidden && !document\.hidden\) sendSetting\(\{op:'get-tailnet'\}\)/);
assert.match(page, /if \(missing && !\$\('page-link'\)\.hidden && !document\.hidden\) sendSetting\(\{op:'get'\}\)/);
assert.doesNotMatch(page, /page-tailnet|nav-tailnet/);

const setupStart = page.indexOf('const setupOp =');
const setupEnd = page.indexOf("$('keepGoing').onclick", setupStart);
assert.ok(setupStart >= 0 && setupEnd > setupStart);
const sent = [];
const send = (action, {request}) => sent.push([action, JSON.parse(request)]);
get('setup').dataset = {};
get('stopSetup').close = () => {};
get('steps').children = [];
const document = {body: {classList: {add() {}}}, querySelectorAll: () => []};
const {showSetup, passwordValid} = new Function('$', 'send', 'document',
  `${page.slice(setupStart, setupEnd)}; return {showSetup, passwordValid};`)(get, send, document);
for (const state of [{step: 'welcome'}, {step: 'failed', failed: 'installing'}, {step: 'failed', failed: 'downloading'}]) {
  showSetup({...state, user: 'guest-user'});
  assert.equal(get('setupLogin').hidden, false);
  assert.equal(get('setupUser').value, 'guest-user');
  assert.equal(get('setupPassword').value, '');
  assert.equal(get('setupGo').disabled, true);
  get('setupGo').onclick();
  get('setupPassword').value = '111';
  get('setupPassword').oninput();
  assert.equal(get('setupGo').disabled, true);
  get('setupPassword').value = '1111';
  get('setupPassword').oninput();
  assert.equal(get('setupGo').disabled, false);
  get('showSetupPassword').onclick();
  assert.equal(get('setupPassword').type, 'text');
  get('setupGo').onclick();
  assert.deepEqual(sent.splice(0), [['setup', {op: 'create', password: '1111'}]]);
  assert.equal(get('setupPassword').value, '');
  assert.equal(get('setupPassword').type, 'password');
}
showSetup({step: 'done'});
assert.equal(get('setupLogin').hidden, true);
assert.equal(get('setupGo').disabled, false);

console.log('tailnet settings ok');
