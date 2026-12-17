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
const make = (tag, textContent, className) => ({tag, textContent, className, append(...children) { this.children = children; }});
const show = new Function('$', 'make', `${page.slice(start, end)}; return showTailnet;`)(get, make);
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

function testRemoteConnectionStates() {
  const remoteServices = [
    {name: '远程登录（SSH）', port: 22},
    {name: '屏幕共享', port: 5900},
  ];
  const list = get('remoteServices');
  list.children = [];
  list.replaceChildren = (...rows) => { list.children = rows; };
  const rows = () => list.children.map(row => [row.children[0].children[0].textContent, row.children[1].textContent]);
  const cases = [
    [{}, '未启用 Tailscale，无法从外部连入。'],
    [{enabled: true, state: 'login_required'}, '请先登录 Tailscale，外部设备才能连入。'],
    [{enabled: true, state: 'device_approval'}, '请等待管理员批准此设备，外部设备才能连入。'],
    [{enabled: true, state: 'connected', waitingApproval: true}, /获准的 Tailscale 设备可用 SSH 或屏幕共享客户端.*子电脑的用户名和创建时设定的密码/,
      'node · 100.64.0.1'],
    [{enabled: true, state: 'connected', name: '', ips: ['100.64.0.1']}, /连接上方节点名或地址/, '100.64.0.1'],
    [{enabled: true, state: 'connected', error: 'host_addresses_unavailable'}, 'Tailscale 尚不可用，无法从外部连入。'],
    [{enabled: true, state: 'disconnected'}, 'Tailscale 尚不可用，无法从外部连入。'],
    [{}, '未启用 Tailscale，无法从外部连入。'],
  ];
  for (const [state, note, address] of cases) {
    show({...base, ...state, remoteServices});
    assert.equal(visible('remoteConnection'), true);
    assert.deepEqual(rows(), [['远程登录（SSH）', '端口 22'], ['屏幕共享', '端口 5900']]);
    assert.equal(visible('remoteAddress'), !!address);
    assert.equal(get('remoteAddress').textContent, address || '');
    const actual = get('remoteStatus').textContent;
    if (note instanceof RegExp) assert.match(actual, note);
    else assert.equal(actual, note);
  }
  show({...base, remoteServices: [{name: '测试服务', port: 12345}]});
  assert.deepEqual(rows(), [['测试服务', '端口 12345']]);
}
testRemoteConnectionStates();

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
