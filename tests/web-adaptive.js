const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const source = fs.readFileSync(path.join(__dirname, "../gateway/web/apple-adaptive.js"), "utf8")
    .replace('import init, { Standard } from "./zdesk/zdesk_apple_adaptive.js";', 'const init = null, Standard = null;');
const decoder = import("data:text/javascript;base64," + Buffer.from(source).toString("base64"));

test("自适应解码分片接收并只绘制目标区域", async () => {
    const { AppleAdaptiveDecoder } = await decoder;
    const buffer = new ArrayBuffer(4 * 4 * 4);
    const pixels = new Uint8Array(buffer);
    for (let i = 0; i < pixels.length; i++) pixels[i] = i;
    const calls = [];
    const codec = { resize: (...x) => calls.push(["resize", ...x]), pixels: () => 0,
        decode: (...x) => { calls.push(["decode", ...x]); return true; }, free: () => calls.push(["free"]) };
    const instance = new AppleAdaptiveDecoder(codec, { buffer });
    let waiting = true;
    const sock = { rQwait: name => name === "Adaptive data" && waiting, rQshift32: () => 2,
        rQshiftBytes: () => new Uint8Array([3, 4]) };
    const display = { width: 4, height: 4, blitImage: (...x) => calls.push(["blit", ...x]) };
    assert.equal(instance.decodeRect(1, 1, 2, 2, sock, display), false);
    waiting = false;
    assert.equal(instance.decodeRect(1, 1, 2, 2, sock, display), true);
    assert.deepEqual(calls[0], ["resize", 4, 4]);
    assert.deepEqual(calls[1], ["decode", 1, 1, 2, 2, new Uint8Array([3, 4])]);
    assert.deepEqual([...calls[2][5]], [...pixels.slice(20, 28), ...pixels.slice(36, 44)]);
    assert.throws(() => instance.decodeRect(3, 0, 2, 1, sock, display), /Invalid/);
    assert.equal(instance.failed, true);
    instance.close();
    assert.deepEqual(calls.at(-1), ["free"]);
});


test("拒绝超长画面消息并允许回退", async () => {
    const { AppleAdaptiveDecoder } = await decoder;
    const instance = new AppleAdaptiveDecoder({ resize() {}, free() {} }, { buffer: new ArrayBuffer(64) });
    const sock = { rQwait: () => false, rQshift32: () => 64 * 1024 * 1024 + 1 };
    assert.throws(() => instance.decodeRect(0, 0, 1, 1, sock, { width: 4, height: 4 }), /too large/);
    assert.equal(instance.failed, true);
    instance.close();
});
