const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const read = file => fs.readFileSync(path.join(__dirname, '../gateway/web', file));
const html = read('index.html').toString();
assert.match(html, /rel="manifest" href="\/manifest.webmanifest"/);
assert.match(html, /rel="apple-touch-icon" href="\/icon-180.png"/);
const manifest = JSON.parse(read('manifest.webmanifest'));
assert.equal(manifest.display, 'standalone');
assert.equal(manifest.start_url, './');
assert.equal(manifest.scope, './');
assert.ok(manifest.name && manifest.short_name);
for (const size of [180, 192, 512]) {
    const file = 'icon-' + size + '.png';
    if (size !== 180) assert.ok(manifest.icons.some(icon =>
        icon.src === file && icon.type === 'image/png' && icon.sizes === size + 'x' + size));
    const data = read(file);
    assert.equal(data.toString('ascii', 1, 4), 'PNG');
    assert.equal(data.readUInt32BE(16), size);
    assert.equal(data.readUInt32BE(20), size);
}
console.log('web manifest ok');
