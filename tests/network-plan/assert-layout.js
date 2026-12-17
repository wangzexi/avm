const failures = [];
const check = (ok, description) => { if (!ok) failures.push(description); };
const select = query => document.querySelector(query);
const all = (root, query) => [...root.querySelectorAll(query)];
const visible = element => {
  const box = element?.getBoundingClientRect();
  return !!(box?.width && box.height && getComputedStyle(element).visibility === 'visible');
};

try {
  window.avmPlanUpdate(fixture);
} catch (error) {
  failures.push('注入夹具失败 ' + (error.stack || error));
}
await document.fonts.ready;
// 离屏视图可能暂停动画帧，下面读取布局尺寸时会同步完成排版。
await new Promise(resolve => setTimeout(resolve, 0));

check(innerWidth === 1060 && innerHeight === 640, `页面尺寸为 ${innerWidth}×${innerHeight}`);
check(matchMedia('(prefers-color-scheme: dark)').matches === (theme === 'dark'), '页面外观与主电脑指定的外观不符');
check(select('#nav-net')?.getAttribute('aria-current') === 'page', '当前标签应为网络设置');
check(visible(select('#editor')) === configured, '分流编辑器可见状态不符');
check(visible(select('#welcome')) === !configured, '欢迎页可见状态不符');

const shape = element => {
  if (!visible(element)) return null;
  const css = getComputedStyle(element, '::before');
  return {
    visible: css.display !== 'none' && css.content !== 'none' && css.content !== 'normal' &&
      parseFloat(css.width) > 0 && parseFloat(css.height) > 0,
    radius: css.borderTopLeftRadius,
    clip: css.clipPath,
  };
};
let markers = null;
if (custom) {
  const id = 'custom-office', label = `.mod[data-id=${id}]`;
  const waiting = select('#library ' + label);
  check(visible(waiting) && waiting.textContent === '公司内网', '目标库缺少可见的自定义目的地');
  check(!select('#canvas ' + label), '拖放前自定义目的地已在线路图上');
  const drop = select('#canvas section.rule[data-rule=other]')?.previousElementSibling;
  if (waiting && drop?.classList.contains('rowgap')) {
    const color = getComputedStyle(waiting, '::before').backgroundColor;
    const transfer = new DataTransfer();
    waiting.dispatchEvent(new DragEvent('dragstart', {bubbles:true, dataTransfer:transfer}));
    drop.dispatchEvent(new DragEvent('drop', {bubbles:true, cancelable:true, dataTransfer:transfer}));
    for (let i = 0; i < 50 && !select('#canvas ' + label); i++) {
      await new Promise(resolve => setTimeout(resolve, 10));
    }
    const placed = select('#canvas ' + label), row = placed?.closest('.rule');
    check(visible(placed) && placed.textContent === '公司内网' && row?.dataset.rule === id &&
      row.nextElementSibling?.nextElementSibling?.dataset.rule === 'other', '拖放后自定义目的地未在「其他」之前单独成行');
    check(!select('#library ' + label), '拖放后自定义目的地仍留在目标库');
    check(placed && getComputedStyle(placed, '::before').backgroundColor === color, '拖放前后自定义目的地颜色不一致');
    check(row?.textContent.includes('阻断'), '新放置的自定义目的地应等待配置线路');
  } else {
    check(false, '缺少自定义目的地的拖放起点或落点');
  }
} else if (configured) {
  const rows = all(document, '#canvas [data-rule].rule');
  check(rows.length > 0, '分流图没有渲染任何行');
  const rowModules = rows.map(row => all(row, '.mod'));
  check(rowModules.every(modules => modules.length > 0), '有分流行缺少目的地标签');
  const labels = rows.map((row, i) => [row.dataset.rule, rowModules[i].map(label => [label.dataset.id, label.textContent])]);
  const expected = [
    ['claude', [['claude', 'Claude'], ['chatgpt', 'ChatGPT'], ['gemini', 'Gemini'], ['udp', 'UDP']]],
    ['cn', [['cn', '中国大陆'], ['lan', '本地网络']]],
    ['other', [['other', '其他']]],
  ];
  check(JSON.stringify(labels) === JSON.stringify(expected), '目的地分行不符 ' + JSON.stringify(labels));
  check(rows.every((row, i) => visible(row) && rowModules[i].every(visible)), '有分流行或目的地标签不可见');
  const stages = all(document, '#canvas [data-rule=claude] .path .stage')
    .map(stage => all(stage, '.chip').map(chip => chip.dataset.id));
  check(JSON.stringify(stages) === JSON.stringify([['demo-a', 'demo-b'], ['manual']]),
    'Claude 行的节点和跳数不符 ' + JSON.stringify(stages));
  check(select('#ruleShelf .listhead span')?.textContent === '目标库', '目标库标题不符');
  const library = all(document, '#library .mod');
  check(library.length > 0, '目标库没有渲染任何标签');
  const grok = library.find(label => label.dataset.id === 'grok');
  check(visible(grok) && grok.textContent === 'Grok', '目标库缺少可见的 Grok');
  const placed = new Set(expected.flatMap(([, row]) => row.map(([id]) => id)));
  const waiting = fixture.presets.filter(preset => !placed.has(preset.id)).map(({id, name}) => [id, name]);
  check(JSON.stringify(library.map(label => [label.dataset.id, label.textContent])) === JSON.stringify(waiting),
    '目标库与未放到分流图上的预设不符');
  check(select('#nodes details[open] summary .name')?.textContent === '示例订阅', '示例订阅分组未展开');
  check(all(document, '#nodes .node').length === fixture.nodes.length, '节点列表数量不符');
  const udp = select('#canvas .mod[data-id=udp]');
  const site = select('#canvas .mod[data-id=claude]');
  check(udp && site, '分流图缺少 UDP 或 Claude 标签');
  markers = {
    udp: shape(udp),
    site: shape(site),
  };
  const udpClip = markers.udp?.clip.replace(/\b0(?:px|%)(?=[\s,)])/g, '0').replace(/\s*,\s*/g, ',');
  check(markers.udp?.visible && udpClip === 'polygon(50% 0,100% 50%,50% 100%,0 50%)' && markers.udp.radius === '0px' &&
    markers.site?.visible && markers.site.clip === 'none' && markers.site.radius === '50%',
    'UDP 标记应为菱形，网站标记应为圆点 ' + JSON.stringify(markers));
} else {
  check(visible(select('#welcome > b')) && select('#welcome > b').textContent.includes('粘贴订阅链接'),
    '欢迎页缺少引导文案');
  check(visible(select('#firstLink')) && visible(select('#start')), '欢迎页缺少输入框或开始按钮');
}

// 分流图允许横向滚动，文字应完整留在各自的标签、节点或结果框内。
for (const element of all(document, 'nav *, #page-net *')) {
  if (!(element instanceof HTMLElement) || !element.clientWidth || !visible(element)) continue;
  const hasText = [...element.childNodes].some(child => child.nodeType === Node.TEXT_NODE && child.textContent.trim());
  if (!hasText && !element.matches('.mods, #library, .adding, .node, .chip, .target')) continue;
  const {scrollWidth, clientWidth} = element;
  if (scrollWidth > clientWidth) {
    failures.push(`文字横向溢出「${element.innerText.trim()}」（${scrollWidth} > ${clientWidth}）`);
  }
}

return {
  failures: [...window.avmTestErrors, ...failures],
  palette: [getComputedStyle(document.body).backgroundColor, getComputedStyle(document.body).color],
  markers,
  ...(capture ? {dom: document.documentElement.outerHTML, text: select('#page-net').innerText} : {}),
};
