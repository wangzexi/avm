// 目的地分组：直接从页面里取出分组代码来测。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const page = fs.readFileSync(path.join(__dirname, '../vm-go/network_plan.html'), 'utf8');
const from = page.indexOf('// 目的地按分组摆成行');
const to = page.indexOf('function ruleFor(');
assert.ok(from >= 0 && to > from, '页面里找不到分组代码');

const direct = 'avm-host-direct';
const presets = [
  {id: 'claude', name: 'Claude', samples: [{name: 'Claude'}]},
  {id: 'chatgpt', name: 'ChatGPT', follows: 'claude', samples: [{name: 'ChatGPT'}]},
  {id: 'gemini', name: 'Gemini', follows: 'claude', samples: [{name: 'Gemini'}]},
  {id: 'grok', name: 'Grok', extra: true, samples: [{name: 'Grok'}]},
  {id: 'cn', name: '中国大陆'},
  {id: 'lan', name: '本地网络', follows: 'cn'},
  {id: 'google', name: 'Google', extra: true},
  {id: 'udp', name: 'UDP', follows: 'claude'},
  {id: 'other', name: '其他'},
];
let rules = {}, sites = {}, tested = {}, notes = [], changes = 0;
const ruleFor = id => rules[id] || {stages: id === 'lan' ? [[direct]] : []};
const api = new Function('presets', 'state', 'ruleFor', 'direct', 'toast', 'renderNodes', 'change', `
  const lan = 'lan', other = 'other';
  let rules, sites, tested;
  const load = s => ({rules, sites, tested} = s);
  ${page.slice(from, to)}
  return {groupsNow, moveModule, moveRow, shelveModule, load, get rules() { return rules; }};
`)(presets, null, id => api.rules[id] || {stages: id === 'lan' ? [[direct]] : []}, direct, m => notes.push(m), () => {}, () => { changes++; });
const set = value => { rules = value; api.load({rules, sites, tested}); };
const shape = () => api.groupsNow().map(g => g.modules.join('+'));
const cases = {
  '旧布局里 AI 四个目的地同一行': () => {
    set({claude: {stages: [['a']]}, other: {stages: [['b']]}});
    assert.deepEqual(shape(), ['claude+chatgpt+gemini+udp', 'cn+lan', 'other']);
  },
  '把 Gemini 拖到行间单独成行，继承原线路': () => {
    set({claude: {stages: [['a']]}, other: {stages: [['b']]}});
    api.moveModule('gemini', {at: 2});
    assert.deepEqual(shape(), ['claude+chatgpt+udp', 'cn+lan', 'gemini', 'other']);
    assert.deepEqual(api.rules.gemini.stages, [['a']]);
    assert.deepEqual(api.rules.claude.members, ['chatgpt', 'udp']);
  },
  '拖进另一行就合并': () => {
    set({claude: {stages: [['a']]}, cn: {stages: [[direct]]}, lan: {stages: [[direct]]}, other: {stages: []}});
    assert.deepEqual(shape().slice(1), ['cn', 'lan', 'other']);
    api.moveModule('lan', {merge: 'cn'});
    assert.deepEqual(shape(), ['claude+chatgpt+gemini+udp', 'cn+lan', 'other']);
  },
  '组长被拖走后剩下的接着当组长': () => {
    set({claude: {stages: [['a']]}, other: {stages: []}});
    api.moveModule('claude', {merge: 'cn'});
    assert.deepEqual(shape(), ['chatgpt+gemini+udp', 'cn+lan+claude', 'other']);
    assert.deepEqual(api.rules.chatgpt.stages, [['a']]);
  },
  '「其他」不能被拖动，也不能收别的目的地': () => {
    set({claude: {stages: [['a']]}, other: {stages: []}});
    api.moveModule('other', {at: 0});
    api.moveModule('cn', {merge: 'other'});
    assert.deepEqual(shape(), ['claude+chatgpt+gemini+udp', 'cn+lan', 'other']);
  },
  '新建的行排在「其他」前面': () => {
    set({claude: {stages: [['a']]}, other: {stages: []}});
    api.moveModule('cn', {at: 99});
    assert.equal(shape().at(-1), 'other');
  },
  '整行换位置': () => {
    set({claude: {stages: [['a']]}, other: {stages: []}});
    api.moveRow('cn', 0);
    assert.deepEqual(shape(), ['cn+lan', 'claude+chatgpt+gemini+udp', 'other']);
  },
  '本地网络并进走代理的行会提醒': () => {
    set({claude: {stages: [['a']]}, other: {stages: []}});
    notes = [];
    api.moveModule('lan', {merge: 'claude'});
    assert.equal(notes.length, 1);
  },
  '目标库里的不在图上；拖进来先照抄「其他」的线路': () => {
    set({claude: {stages: [['a']]}, other: {stages: [['b']]}});
    assert.ok(!shape().join().includes('google'));
    api.moveModule('google', {at: 1});
    assert.deepEqual(shape(), ['claude+chatgpt+gemini+udp', 'google', 'cn+lan', 'other']);
    assert.deepEqual(api.rules.google.stages, [['b']]);
  },
  '拖回目标库就从图上拿掉，内置的记在「其他」上，拖回来就清掉': () => {
    set({claude: {stages: [['a']]}, other: {stages: [['b']]}});
    api.moveModule('google', {merge: 'cn'});
    api.shelveModule('google');
    api.shelveModule('claude');
    assert.deepEqual(shape(), ['chatgpt+gemini+udp', 'cn+lan', 'other']);
    assert.deepEqual(api.rules.other.off, ['claude']);
    api.moveModule('claude', {merge: 'chatgpt'});
    assert.deepEqual(api.rules.other.off, []);
    assert.deepEqual(shape()[0], 'chatgpt+gemini+udp+claude');
  },
  '本地网络和「其他」拿不下去': () => {
    set({other: {stages: []}});
    api.shelveModule('lan');
    api.shelveModule('other');
    assert.ok(shape().join().includes('lan'));
    assert.equal(shape().at(-1), 'other');
  },
};
for (const [name, run] of Object.entries(cases)) {
  try {
    run();
  } catch (error) {
    console.error('失败：' + name);
    throw error;
  }
}
// 和后台 Layout 共用的用例：页面画的分行要和实际走的一致。
const shared = JSON.parse(fs.readFileSync(path.join(__dirname, 'layout-cases.json'), 'utf8'));
for (const {name, rules: saved, rows} of shared.cases) {
  presets.splice(0, presets.length, ...shared.presets);
  set(structuredClone(saved));
  assert.deepEqual(shape(), rows.map(row => row.join('+')), name);
}
console.log(`ai split ok (${Object.keys(cases).length + shared.cases.length})`);
