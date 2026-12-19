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
assert.equal(visible('tailnetState'), true);
assert.equal(get('tailnetState').textContent, '需要登录');
assert.equal(visible('tailnetLogin'), true);
assert.equal(visible('tailnetExitRow'), false);
assert.equal(visible('tailnetDetails'), false);
show({...base, enabled: true, state: 'connected'});
// 已连接是常态：主行不写，状态放进连接详情，摘要行带「在线」标记。
assert.equal(visible('tailnetState'), false);
assert.equal(get('tailnetStatusText').textContent, '已连接');
assert.equal(visible('tailnetBadge'), true);
for (const id of ['tailnetExitRow', 'tailnetDetails', 'tailnetNameRow', 'tailnetIPsRow']) assert.equal(visible(id), true, id);
assert.equal(visible('tailnetLogout'), false);
show({...base, enabled: true, state: 'connected', waitingApproval: true});
assert.match(get('tailnetExitNote').textContent, /等待管理员/);
show(base);
assert.equal(visible('tailnetState'), false);
assert.equal(visible('tailnetBadge'), false);
assert.equal(get('tailnetJoin').checked, false);
assert.equal(visible('tailnetLogin'), false);
assert.match(page, /if \(id === 'link'\) sendSetting\(\{op:'get-tailnet'\}\)/);
assert.match(page, /if \(!\$\('page-link'\)\.hidden && !document\.hidden\) sendSetting\(\{op:'get-tailnet'\}\)/);
assert.match(page, /if \(missing && !\$\('page-link'\)\.hidden && !document\.hidden\) sendSetting\(\{op:'get'\}\)/);
assert.doesNotMatch(page, /page-tailnet|nav-tailnet/);

function testRemoteConnectionStates() {
  const remoteServices = [
    {name: 'SSH', port: 22},
    {name: '远程桌面', port: 5900},
  ];
  const list = get('remoteServices');
  list.children = [];
  list.replaceChildren = (...rows) => { list.children = rows; };
  const rows = () => list.children.map(row => [row.children[0].children[0].textContent, row.children[1].textContent]);
  const cases = [
    [{enabled: true, state: 'login_required'}, '请先登录 Tailscale，外部设备才能连入。'],
    [{enabled: true, state: 'device_approval'}, '请等待管理员批准此设备，外部设备才能连入。'],
    [{enabled: true, state: 'connected', waitingApproval: true}, /用上方节点名或地址连接，账号是子电脑的用户名和密码/,
      'node · 100.64.0.1'],
    [{enabled: true, state: 'connected', name: '', ips: ['100.64.0.1']}, /用上方节点名或地址连接/, '100.64.0.1'],
    [{enabled: true, state: 'connected', error: 'host_addresses_unavailable'}, 'Tailscale 尚不可用，无法从外部连入。'],
    [{enabled: true, state: 'disconnected'}, 'Tailscale 尚不可用，无法从外部连入。'],
  ];
  for (const [state, note, address] of cases) {
    show({...base, ...state, remoteServices});
    assert.equal(visible('remoteConnection'), true);
    assert.deepEqual(rows(), [['SSH', '端口 22'], ['远程桌面', '端口 5900']]);
    assert.equal(visible('remoteAddress'), !!address);
    assert.equal(get('remoteAddress').textContent, address || '');
    const actual = get('remoteStatus').textContent;
    if (note instanceof RegExp) assert.match(actual, note);
    else assert.equal(actual, note);
  }
  show({...base, enabled: true, state: 'connected', remoteServices: [{name: '测试服务', port: 12345}]});
  assert.deepEqual(rows(), [['测试服务', '端口 12345']]);
  // 没加入 Tailscale 时外部连不进来，整块不显示。
  for (const state of [{}, {state: 'logout_pending', savedLogin: true}]) {
    show({...base, ...state, remoteServices});
    assert.equal(visible('remoteConnection'), false);
  }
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

function testControlSwitches() {
  const start = page.indexOf('const controlSwitches =');
  const end = page.indexOf('// 用户在系统设置里打开开关后', start);
  assert.ok(start >= 0 && end > start);
  const show = new Function('$', 'sendSetting', 'toast', `${page.slice(start, end)}; return showControls;`)(
    get, request => sent.push(request), () => {},
  );
  const capabilities = [
    ['hostControl', 'confirmSSH', 'cancelSSH', 'confirmSSHInclude'],
    ['hostScreen', 'confirmHostScreen', 'cancelHostScreen', 'enableHostScreen'],
    ['guestShell', 'confirmGuestShell', 'cancelGuestShell', 'enableGuestShell'],
    ['guestScreen', 'confirmGuestScreen', 'cancelGuestScreen', 'enableGuestScreen'],
  ];
  for (const [name, dialog, cancel, confirm] of capabilities) {
    get(dialog).showModal = () => { get(dialog).open = true; };
    get(dialog).close = () => { get(dialog).open = false; };
    show({});
    assert.equal(visible('copy-' + name), false, name);
    get(name).checked = true;
    get(name).onchange();
    assert.equal(get(name).checked, false);
    assert.equal(get(dialog).open, true);
    get(cancel).onclick();
    assert.equal(get(dialog).open, false);
    assert.deepEqual(sent.splice(0), []);

    get(name).checked = true;
    get(name).onchange();
    get(confirm).onclick();
    assert.equal(get(dialog).open, false);
    assert.deepEqual(sent.splice(0), [{op: 'pref', name, on: true, confirmed: true}]);
    show({[name]: true});
    assert.equal(get(name).checked, true);
    assert.equal(visible('copy-' + name), true);
    for (const [other] of capabilities) {
      if (other === name) continue;
      assert.equal(get(other).checked, false, other);
      assert.equal(visible('copy-' + other), false, other);
    }
    get('copy-' + name).onclick();
    assert.deepEqual(sent.splice(0), [{op: 'copy', name}]);
    get(name).checked = false;
    get(name).onchange();
    assert.deepEqual(sent.splice(0), [{op: 'pref', name, on: false}]);
  }

  show({hostControl: true});
  assert.equal(visible('ssh-config'), true);
  assert.equal(visible('addSSHInclude'), true);
  assert.equal(visible('ssh-config-granted'), false);
  get('addSSHInclude').onclick();
  assert.equal(get('hostControl').checked, true);
  assert.equal(get('confirmSSH').open, true);
  assert.deepEqual(sent.splice(0), []);
  get('cancelSSH').onclick();
  assert.equal(get('hostControl').checked, true);
  get('addSSHInclude').onclick();
  get('confirmSSHInclude').onclick();
  assert.deepEqual(sent.splice(0), [{op: 'pref', name: 'hostControl', on: true, confirmed: true}]);
  show({hostControl: true, sshInclude: true});
  assert.equal(visible('addSSHInclude'), false);
  assert.equal(visible('ssh-config-granted'), true);
  show({hostControl: false, sshInclude: true});
  assert.equal(visible('ssh-config'), false);

  show({guestShell: true, permissions: {screen: true, input: true}});
  assert.equal(visible('perm-screen'), false);
  assert.equal(visible('perm-input'), false);
  for (const permissions of [{}, {screen: true}, {input: true}, {input: true, screen: true}]) {
    show({guestScreen: true, permissions});
    for (const name of ['screen', 'input']) {
      assert.equal(visible('perm-' + name), true);
      assert.equal(visible('ask-' + name), !permissions[name]);
      assert.equal(visible('granted-' + name), !!permissions[name]);
    }
  }
  show({guestScreen: true});
  for (const name of ['screen', 'input']) {
    get('ask-' + name).onclick();
    assert.deepEqual(sent.splice(0), [{op: 'permission', name}]);
  }
  assert.doesNotMatch(page, /id="(?:guestControl|perm-shell|grantedList)"/);
}
testControlSwitches();

const web = {...base, enabled: true, state: 'connected', remoteServices: [{name:'SSH', port:22}], webDesktop: true, webDesktopURL:'http://100.64.0.1:8080/'};
show(web);
assert.equal(get('webDesktop').checked, true);
assert.equal(get('webDesktopURL').textContent, web.webDesktopURL);
show({...web, webDesktopURL:''});
assert.equal(get('webDesktopURL').textContent, '正在获取网页地址…');
show({...web, webDesktop:false});
assert.equal(visible('webDesktopURL'), false);
assert.equal(get('webDesktopURL').textContent, '');
console.log('tailnet settings ok');
