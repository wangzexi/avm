const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");

const source = fs.readFileSync(path.join(__dirname, "../gateway/web/desktop-controls.js"));
const controls = import("data:text/javascript;base64," + source.toString("base64"));

test("会话标识使用 16 字节随机值", async () => {
    const { sessionID } = await controls;
    const requested = [];
    const id = sessionID({
        getRandomValues(bytes) {
            requested.push(bytes.length);
            return bytes.fill(42);
        },
    });
    assert.deepEqual(requested, [16]);
    assert.match(id, /^(2a){16}$/);
});

test("高延迟、低带宽和省流量模式降低编码质量", async () => {
    const { desktopQuality } = await controls;
    assert.deepEqual(desktopQuality(undefined, 20), { qualityLevel: 7, compressionLevel: 2 });
    assert.deepEqual(desktopQuality({ rtt: 220 }, 20), { qualityLevel: 5, compressionLevel: 3 });
    for (const [link, probe] of [[{}, 600], [{ downlink: .5 }, 20], [{ saveData: true }, 20]]) {
        assert.deepEqual(desktopQuality(link, probe), { qualityLevel: 3, compressionLevel: 5 });
    }
});

test("适配开启时串行发送最新尺寸，关闭时释放", async () => {
    const { fitController } = await controls;
    const calls = [];
    let finishEnable;
    const enabled = new Promise(resolve => { finishEnable = resolve; });
    const portrait = { width: 360, height: 640 };
    const landscape = { width: 640, height: 360 };
    const fit = fitController(body => {
        calls.push(body);
        return body.mode === "enable" ? enabled : 204;
    }, assert.fail);
    await fit.resize(portrait);
    const enabling = fit.set(true, portrait);
    await fit.resize({ width: 640, height: 380 });
    await fit.resize(landscape);
    finishEnable(204);
    await enabling;
    await fit.set(false, landscape);
    await fit.resize(portrait);
    assert.deepEqual(calls, [
        { mode: "enable", ...portrait },
        { mode: "update", ...landscape },
        { mode: "disable", ...landscape },
    ]);
});

test("适配被另一台设备抢占后不会在转屏时重新抢占", async () => {
    const { fitController } = await controls;
    const modes = [];
    const errors = [];
    const fit = fitController(({ mode }) => {
        modes.push(mode);
        return mode === "update" ? 409 : 204;
    }, (...error) => errors.push(error));
    const size = { width: 360, height: 640 };
    await fit.set(true, size);
    await fit.resize(size);
    await fit.resize(size);
    await fit.set(true, size);
    assert.deepEqual(modes, ["enable", "update", "enable"]);
    assert.deepEqual(errors, [[409, false]]);
});

test("适配开启请求未完成时关闭，成功后立即释放", async () => {
    const { fitController } = await controls;
    const calls = [];
    let finishEnable;
    const enabled = new Promise(resolve => { finishEnable = resolve; });
    const size = { width: 360, height: 640 };
    const fit = fitController(({ mode }) => {
        calls.push(mode);
        return mode === "enable" ? enabled : 204;
    }, assert.fail);
    const opening = fit.set(true, size);
    await fit.set(false, size);
    finishEnable(204);
    await opening;
    assert.deepEqual(calls, ["enable", "disable"]);
});


test("触控板相对移动并在当前位置点击", async () => {
    const { trackpadController } = await controls;
    const sent = [];
    const pad = trackpadController((...event) => sent.push(event));
    pad.start(1, 30, 40);
    pad.move(1, 50, 50, 200, 100);
    pad.end(1);
    assert.deepEqual(sent, [[.6, .6, 0]]);
    pad.start(2, 300, 500);
    pad.end(2);
    assert.deepEqual(sent.slice(1), [[.6, .6, 1], [.6, .6, 0]]);
    pad.start(3, 0, 0);
    pad.move(3, 1000, -1000, 200, 100);
    pad.end(3, true);
    assert.deepEqual(sent.at(-1), [1, 0, 0]);
    pad.start(4, 1, 1);
    pad.cancel();
    pad.end(4);
    assert.equal(sent.length, 4);
});

test("虚拟鼠标支持按住拖动、松开和滚轮", async () => {
    const { trackpadController } = await controls;
    const sent = [];
    const pad = trackpadController((...event) => sent.push(event));
    pad.button(1, true);
    assert.equal(pad.start(2, 0, 0), true);
    pad.move(2, 20, 10, 200, 100);
    pad.end(2);
    pad.button(1, false);
    pad.wheel(16);
    assert.deepEqual(sent, [[.5, .5, 1], [.6, .6, 1], [.6, .6, 0], [.6, .6, 16], [.6, .6, 0]]);
    pad.button(4, true);
    pad.cancel();
    assert.deepEqual(sent.slice(-2), [[.6, .6, 4], [.6, .6, 0]]);
});
