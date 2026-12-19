import RFB from "/novnc/core/rfb.js";
import KeyTable from "/novnc/core/input/keysym.js";
import keysyms from "/novnc/core/input/keysymdef.js";
import { desktopQuality, fitController, sessionID, trackpadController, receiveRate, formatReceiveRate, savedLogin, inputModePreference } from "./desktop-controls.js";

const element = id => document.getElementById(id);
const status = element("status");
const toolbar = element("toolbar");
const metrics = element("connection-metrics");
const mouseButtons = element("mouse-buttons");
const viewport = element("viewport");
const screen = element("screen");
const login = element("login");
const username = element("username");
const password = element("password");
const fit = element("fit");
const keyboard = element("keyboard");
const pointerMode = element("pointer-mode");
const touchMode = element("touch-mode");
const trackpad = element("trackpad");
const cursor = element("trackpad-cursor");
const typing = element("typing");
const reconnect = element("reconnect");
const link = navigator.connection;
const remembered = savedLogin(() => localStorage);
const inputMode = inputModePreference(() => localStorage);
for (const [name, input] of [["username", username], ["password", password]]) {
    const saved = remembered.read(name);
    if (saved !== null) input.value = saved;
    input.addEventListener("input", () => remembered.write(name, input.value));
}

let session = null;
let adaptiveDisabled = false;
let scale = 1;
let gesture = null;
let composing = false;
let submittedCredentials = null;
const sentinel = "\u200b";
// If WebAssembly is unavailable, the connection uses the existing VNC codecs.
const adaptiveFactory = import("./apple-adaptive.js")
    .then(module => module.loadAppleAdaptive()).catch(() => null);

function setFit(enabled) {
    fit.setAttribute("aria-pressed", String(enabled));
}

function resetZoom() {
    scale = 1;
    gesture = null;
    screen.style.width = screen.style.height = "100%";
    viewport.scrollTo(0, 0);
}

function clearCredentials() {
    if (!submittedCredentials) return;
    submittedCredentials.username = submittedCredentials.password = "";
    submittedCredentials = null;
}

function showDisconnected(message) {
    clearCredentials();
    status.textContent = message;
    toolbar.hidden = true;
    metrics.innerHTML = "↓ —<br>往返 —";
    login.hidden = true;
    username.value = password.value = "";
    typing.blur();
    typing.value = sentinel;
    composing = false;
    reconnect.hidden = false;
    setFit(false);
    setTrackpad(false);
    resetZoom();
}

function viewportSize() {
    return { width: Math.max(1, viewport.clientWidth), height: Math.max(1, viewport.clientHeight) };
}

async function probe(current) {
    const started = performance.now();
    const timeout = new AbortController();
    const timer = setTimeout(() => timeout.abort(), 3000);
    try {
        const response = await fetch("/", { method: "HEAD", cache: "no-store", signal: timeout.signal });
        if (response.ok) {
            const sample = performance.now() - started;
            current.latency = current.latency ? current.latency * .6 + sample * .4 : sample;
            current.displayLatency = Math.round(sample);
        } else {
            current.displayLatency = null;
        }
    } catch {
        current.latency = 1000;
        current.displayLatency = null;
    } finally {
        clearTimeout(timer);
    }
    if (session === current && current.connected) {
        Object.assign(current.rfb, desktopQuality(link, current.latency));
    }
}

async function start() {
    reconnect.hidden = true;
    status.textContent = "正在连接…";
    const id = sessionID(window.crypto);
    const url = new URL("/ws", location.href);
    url.protocol = "ws:";
    url.searchParams.set("session", id);

    const factory = adaptiveDisabled ? null : await adaptiveFactory;
    let rfb;
    const rate = receiveRate();
    let appleAdaptive = null;
    try { appleAdaptive = factory?.() || null; } catch { /* use the standard VNC codecs */ }
    try {
        rfb = new RFB(screen, url.href, { shared: true, appleAdaptive, onReceive: count => rate.add(count) });
    } catch {
        appleAdaptive?.close();
        screen.replaceChildren();
        showDisconnected("无法启动远程桌面。");
        return;
    }
    const current = { rfb, appleAdaptive, rate, connected: false, timer: null, probeTimer: null, error: "", latency: 0, displayLatency: null };
    session = current;
    rfb.background = "#101318";
    rfb.scaleViewport = true;
    Object.assign(rfb, desktopQuality(link));
    current.fit = fitController(async body => {
        if (session !== current || !current.connected) return 401;
        try {
            const response = await fetch("/fit?" + url.searchParams, {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify(body),
            });
            return response.status;
        } catch {
            return 0;
        }
    }, (code, enabled) => {
        if (session !== current || !current.connected) return;
        setFit(enabled);
        status.textContent = code === 409 ? "另一台设备正在适配屏幕" : "无法调整屏幕尺寸";
    });

    rfb.addEventListener("credentialsrequired", event => {
        const types = event.detail.types;
        if (types.some(type => type !== "username" && type !== "password")) {
            current.error = "子电脑请求了此页面不支持的认证方式。";
            rfb.disconnect();
            return;
        }
        element("username-label").hidden = !types.includes("username");
        element("password-label").hidden = !types.includes("password");
        username.required = types.includes("username");
        password.required = types.includes("password");
        for (const [name, input] of [["username", username], ["password", password]]) {
            const saved = remembered.read(name);
            if (saved !== null) input.value = saved;
        }
        login.hidden = false;
        status.textContent = "等待登录";
        (username.required ? username : password).focus();
    });
    rfb.addEventListener("securityfailure", () => {
        current.error = "登录失败，请检查子电脑用户名和密码。";
    });
    rfb.addEventListener("connect", () => {
        clearCredentials();
        current.connected = true;
        setTrackpad(inputMode.read());
        toolbar.hidden = false;
        status.textContent = "";
        rate.sample(performance.now());
        probe(current);
        current.probeTimer = setInterval(() => {
            if (!document.hidden) probe(current);
        }, 5000);
        current.timer = setInterval(() => {
            if (document.hidden) return;
            const bps = rate.sample(performance.now());
            const latency = current.displayLatency === null ? "—" : `${current.displayLatency} ms`;
            metrics.innerHTML = `↓ ${formatReceiveRate(bps)}<br>往返 ${latency}`;
        }, 2000);
    });
    rfb.addEventListener("disconnect", event => {
        current.connected = false;
        clearInterval(current.timer);
        clearInterval(current.probeTimer);
        if (session !== current) return;
        session = null;
        if (current.appleAdaptive?.failed) {
            adaptiveDisabled = true;
            showDisconnected("画面优化不可用，请重新连接。");
        } else {
            showDisconnected(current.error || (event.detail.clean ? "已断开" : "连接中断，请重试。"));
        }
    });
}

login.addEventListener("submit", event => {
    event.preventDefault();
    if (!session) return;
    remembered.write("username", username.value);
    remembered.write("password", password.value);
    submittedCredentials = { username: username.value, password: password.value };
    session.rfb.sendCredentials(submittedCredentials);
    username.value = password.value = "";
    login.hidden = true;
    status.textContent = "正在登录…";
});
reconnect.addEventListener("click", start);
window.addEventListener("pagehide", () => session?.rfb.disconnect());
window.addEventListener("pageshow", event => {
    if (event.persisted && !session) start();
});

fit.addEventListener("click", () => {
    if (!session?.connected) return;
    const enabled = fit.getAttribute("aria-pressed") !== "true";
    resetZoom();
    setFit(enabled);
    status.textContent = "";
    session.fit.set(enabled, viewportSize());
});
function syncVisibleHeight() {
    const view = window.visualViewport;
    if (!view || view.scale !== 1) return;
    document.body.style.setProperty("--visible-height", Math.round(view.height) + "px");
}
window.visualViewport?.addEventListener("resize", syncVisibleHeight);
syncVisibleHeight();
document.addEventListener("visibilitychange", () => {
    if (!document.hidden && session?.connected) {
        session.rate.sample(performance.now());
        probe(session);
    }
});
link?.addEventListener("change", () => {
    if (session?.connected) Object.assign(session.rfb, desktopQuality(link, session.latency));
});

for (const name of ["gesturestart", "gesturemove", "gestureend"]) {
    screen.addEventListener(name, event => {
        const { type, clientX, clientY, magnitudeX, magnitudeY } = event.detail;
        if (type !== "pinch" && !(type === "twodrag" && scale > 1)) return;
        event.stopPropagation();
        const distance = Math.hypot(magnitudeX, magnitudeY);
        if (name === "gesturestart") {
            gesture = { magnitudeX, magnitudeY, distance, scale };
            return;
        }
        if (name === "gestureend") {
            gesture = null;
            return;
        }
        if (!gesture) return;
        if (type === "pinch" && gesture.distance > 0) {
            const bounds = viewport.getBoundingClientRect();
            const x = clientX - bounds.left;
            const y = clientY - bounds.top;
            const next = Math.min(4, Math.max(1, gesture.scale * distance / gesture.distance));
            const ratio = next / scale;
            const left = (viewport.scrollLeft + x) * ratio - x;
            const top = (viewport.scrollTop + y) * ratio - y;
            scale = next;
            screen.style.width = screen.style.height = `${scale * 100}%`;
            viewport.scrollTo(left, top);
        } else {
            viewport.scrollBy(gesture.magnitudeX - magnitudeX, gesture.magnitudeY - magnitudeY);
            Object.assign(gesture, { magnitudeX, magnitudeY });
        }
    }, true);
}


function renderPointer(x, y, canvasBounds) {
    const canvas = screen.querySelector("canvas");
    if (!canvas) return;
    const bounds = canvasBounds || canvas.getBoundingClientRect();
    const area = viewport.getBoundingClientRect();
    const px = bounds.left - area.left + x * Math.max(0, bounds.width - 1);
    const py = bounds.top - area.top + y * Math.max(0, bounds.height - 1);
    // SVG 箭头尖端在图形内 (2, 1)，使其对应实际鼠标热点。
    cursor.style.transform = `translate3d(${px - 1.25}px, ${py - .625}px, 0)`;
}
const pad = trackpadController((x, y, buttons) => {
    const rfb = session?.connected && session.rfb;
    const canvas = screen.querySelector("canvas");
    if (!rfb || !canvas) return;
    const bounds = canvas.getBoundingClientRect();
    // noVNC 的鼠标坐标是 canvas 内的 CSS 像素。
    renderPointer(x, y, bounds);
    rfb._sendMouse(x * Math.max(0, bounds.width - 1), y * Math.max(0, bounds.height - 1), buttons);
});
function setTrackpad(enabled) {
    pad.cancel();
    if (session?.rfb?._cursor) session.rfb._cursor.enabled = !enabled;
    trackpad.hidden = !enabled;
    cursor.toggleAttribute("hidden", !enabled);
    mouseButtons.hidden = !enabled;
    pointerMode.setAttribute("aria-pressed", String(enabled));
    touchMode.setAttribute("aria-pressed", String(!enabled));
    if (enabled && session?.connected) {
        const { x, y } = pad.position();
        const canvas = screen.querySelector("canvas");
        if (canvas) {
            const bounds = canvas.getBoundingClientRect();
            session.rfb._sendMouse(x * Math.max(0, bounds.width - 1), y * Math.max(0, bounds.height - 1), 0);
            renderPointer(x, y);
        }
    }
}
for (const [button, enabled] of [[touchMode, false], [pointerMode, true]]) {
    button.addEventListener("click", () => {
        if ((button.getAttribute("aria-pressed") === "true")) return;
        setTrackpad(enabled);
        inputMode.write(enabled);
    });
}
viewport.addEventListener("pointerdown", event => {
    if (event.pointerType === "touch" && document.activeElement === typing) event.preventDefault();
});
trackpad.addEventListener("pointerdown", event => {
    if (!session?.connected) return;
    event.preventDefault();
    if (pad.start(event.pointerId, event.clientX, event.clientY)) trackpad.setPointerCapture(event.pointerId);
});
trackpad.addEventListener("pointermove", event => {
    if (!trackpad.hasPointerCapture(event.pointerId)) return;
    event.preventDefault();
    const bounds = screen.querySelector("canvas")?.getBoundingClientRect();
    if (bounds) pad.move(event.pointerId, event.clientX, event.clientY, bounds.width, bounds.height);
});
for (const name of ["pointerup", "pointercancel", "lostpointercapture"]) {
    trackpad.addEventListener(name, event => pad.end(event.pointerId, name !== "pointerup"));
}

for (const button of mouseButtons.querySelectorAll("[data-button]")) {
    const mask = Number(button.dataset.button);
    button.addEventListener("pointerdown", event => {
        event.preventDefault();
        button.setPointerCapture(event.pointerId);
        pad.button(mask, true);
    });
    for (const name of ["pointerup", "pointercancel", "lostpointercapture"]) {
        button.addEventListener(name, event => {
            if (!button.hasPointerCapture(event.pointerId) && name !== "lostpointercapture") return;
            if (button.dataset.down !== "false") { pad.button(mask, false); button.dataset.down = "false"; }
        });
    }
    button.addEventListener("pointerdown", () => { button.dataset.down = "true"; });
}
for (const button of mouseButtons.querySelectorAll("[data-wheel]")) {
    button.addEventListener("pointerdown", event => { event.preventDefault(); pad.wheel(Number(button.dataset.wheel)); });
}

new ResizeObserver(() => {
    if (!trackpad.hidden) { const { x, y } = pad.position(); renderPointer(x, y); }
}).observe(screen);

function sendKey(key, code) {
    if (session?.connected) session.rfb.sendKey(key, code);
}
function sendText() {
    const value = typing.value.replace(sentinel, "");
    for (const character of value) {
        if (character === "\n") sendKey(KeyTable.XK_Return, "Enter");
        else sendKey(keysyms.lookup(character.codePointAt(0)));
    }
    typing.value = sentinel;
    typing.setSelectionRange(1, 1);
}
keyboard.addEventListener("pointerdown", event => {
    if (document.activeElement === typing) event.preventDefault();
});
keyboard.addEventListener("click", () => {
    if (document.activeElement === typing) {
        typing.blur();
        return;
    }
    typing.value = sentinel;
    typing.focus({ preventScroll: true });
    typing.setSelectionRange(1, 1);
});
typing.addEventListener("focus", () => keyboard.setAttribute("aria-pressed", "true"));
typing.addEventListener("blur", () => keyboard.setAttribute("aria-pressed", "false"));
typing.addEventListener("compositionstart", () => { composing = true; });
typing.addEventListener("compositionend", () => {
    composing = false;
    setTimeout(() => {
        if (!composing) sendText();
    }, 0);
});
typing.addEventListener("input", event => {
    if (!composing && !event.isComposing) sendText();
});
typing.addEventListener("beforeinput", event => {
    if (composing || event.isComposing || !event.cancelable) return;
    const keys = {
        deleteContentBackward: [KeyTable.XK_BackSpace, "Backspace"],
        deleteContentForward: [KeyTable.XK_Delete, "Delete"],
        insertLineBreak: [KeyTable.XK_Return, "Enter"],
        insertParagraph: [KeyTable.XK_Return, "Enter"],
    };
    if (!keys[event.inputType]) return;
    event.preventDefault();
    sendKey(...keys[event.inputType]);
});

start();
