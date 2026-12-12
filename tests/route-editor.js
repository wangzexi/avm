// 网络页拖节点编辑线路的逻辑。直接从页面里取出 put，避免另抄一份。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const page = fs.readFileSync(path.join(__dirname, '../vm-go/network_plan.html'), 'utf8');
const from = page.indexOf('const paths = stages');
const to = page.indexOf('function addTarget(');
assert.ok(from >= 0 && to > from, '页面里找不到线路编辑代码');

const direct = 'avm-host-direct';
const rules = {};
let refused;
const put = new Function('rules', 'ruleFor', 'nodeFor', 'direct', 'toast', 'renderNodes', 'change', `
  let chosen = '';
  ${page.slice(from, to)}
  return put;
`)(rules, id => rules[id], id => id !== 'gone', direct, message => { refused = message; }, () => {}, () => {});

function edit(stages, ...args) {
  rules.other = {stages: structuredClone(stages)};
  refused = '';
  put('other', ...args);
  return rules.other.stages;
}

const cases = {
  '空线路放第一个节点': () => assert.deepEqual(edit([], 'a', 0), [['a']]),
  '拖进已有的组是几选一': () => assert.deepEqual(edit([['a']], 'b', 0), [['a', 'b']]),
  '插到前面是串联': () => assert.deepEqual(edit([['a']], 'b', 0, null, true), [['b'], ['a']]),
  '插到后面是串联': () => assert.deepEqual(edit([['a']], 'b', 1, null, true), [['a'], ['b']]),
  '插到两跳中间': () => assert.deepEqual(edit([['a'], ['c']], 'b', 1, null, true), [['a'], ['b'], ['c']]),
  '同组重复拖入不重复添加': () => assert.deepEqual(edit([['a']], 'a', 0), [['a']]),
  '从组里拆出来单独一跳': () => assert.deepEqual(edit([['a', 'b']], 'b', 0, [0], true), [['b'], ['a']]),
  '移走最后一个节点后原组消失': () => assert.deepEqual(edit([['a'], ['b']], 'a', 1, [0]), [['b', 'a']]),
  '唯一节点挪到后面': () => assert.deepEqual(edit([['a'], ['b'], ['c']], 'a', 3, [0], true), [['b'], ['c'], ['a']]),
  '唯一节点挪到前面': () => assert.deepEqual(edit([['a'], ['b'], ['c']], 'c', 0, [2], true), [['c'], ['a'], ['b']]),
  '直连不能和别的节点组合': () => {
    for (const [stages, id, at, insert] of [[[['a']], direct, 0], [[[direct]], 'a', 0], [[[direct]], 'a', 1, true]]) {
      assert.deepEqual(edit(stages, id, at, null, insert), stages);
      assert.match(refused, /直连/);
    }
  },
  '最多四跳': () => {
    const four = [['a'], ['b'], ['c'], ['d']];
    assert.deepEqual(edit(four, 'e', 4, null, true), four);
    assert.match(refused, /四跳/);
  },
  '组合不超过十六条': () => {
    const full = [['a', 'b', 'c', 'd'], ['e', 'f', 'g', 'h']];
    assert.deepEqual(edit(full, 'i', 1), full);
    assert.match(refused, /16/);
  },
  '已经不存在的节点忽略': () => assert.deepEqual(edit([['a']], 'gone', 0), [['a']]),
};

for (const [name, run] of Object.entries(cases)) {
  try {
    run();
  } catch (error) {
    console.error('失败：' + name);
    throw error;
  }
}
console.log(`route editor ok (${Object.keys(cases).length})`);
