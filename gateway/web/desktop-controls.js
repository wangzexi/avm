export function sessionID(crypto) {
    return Array.from(crypto.getRandomValues(new Uint8Array(16)),
        byte => byte.toString(16).padStart(2, "0")).join("");
}

export function desktopQuality(connection, latency) {
    const bandwidth = connection?.downlink || Infinity;
    const rtt = Math.max(connection?.rtt || 0, latency || 0);
    if (rtt >= 450 || bandwidth < 1 || connection?.saveData) {
        return { qualityLevel: 3, compressionLevel: 5 };
    }
    if (rtt >= 200 || bandwidth < 3) {
        return { qualityLevel: 5, compressionLevel: 3 };
    }
    return { qualityLevel: 7, compressionLevel: 2 };
}

export function fitController(request, onError) {
    let desired = false;
    let active = false;
    let pending = null;
    let busy = false;

    async function flush() {
        if (busy) return;
        busy = true;
        try {
            while (pending) {
                const size = pending;
                pending = null;
                if (!desired && !active) continue;
                const mode = desired ? "enable" : "disable";
                const status = await request({ mode, ...size });
                if (status === 204) {
                    active = mode !== "disable";
                    continue;
                }
                if (status === 409 || mode === "enable") {
                    active = false;
                    desired = false;
                    pending = null;
                }
                onError(status, desired);
            }
        } finally {
            busy = false;
        }
    }

    return {
        set(enable, size) {
            desired = enable;
            pending = size;
            return flush();
        },
    };
}

// 以画面比例保存指针位置，分辨率变化后仍处于相同位置。
export function trackpadController(send) {
    let x = .5, y = .5, touch = null, buttons = 0;
    const clamp = n => Math.max(0, Math.min(1, n));
    return {
        position() { return { x, y }; },
        start(id, clientX, clientY) { if (touch) return false; touch = { id, x: clientX, y: clientY, distance: 0, held: buttons !== 0 }; return true; },
        move(id, clientX, clientY, width, height) {
            if (!touch || touch.id !== id || width <= 0 || height <= 0) return;
            const dx = clientX - touch.x, dy = clientY - touch.y;
            touch.distance += Math.hypot(dx, dy);
            x = clamp(x + dx / width); y = clamp(y + dy / height);
            touch.x = clientX; touch.y = clientY;
            send(x, y, buttons);
        },
        end(id, cancelled = false) {
            if (!touch || touch.id !== id) return;
            if (!cancelled && !touch.held && !buttons && touch.distance < 8) { send(x, y, 1); send(x, y, 0); }
            touch = null;
        },
        button(mask, down) {
            buttons = down ? buttons | mask : buttons & ~mask;
            if (touch && down) touch.held = true;
            send(x, y, buttons);
        },
        wheel(mask) { send(x, y, buttons | mask); send(x, y, buttons); },
        cancel() { touch = null; if (buttons) { buttons = 0; send(x, y, 0); } },
    };
}

// Receive payload bytes over elapsed wall time, including idle periods.
export function receiveRate() {
    let bytes = 0;
    let previous = null;
    return {
        add(count) { bytes += count; },
        sample(now) {
            if (previous === null || now <= previous) { previous = now; bytes = 0; return null; }
            const bps = bytes * 8000 / (now - previous);
            previous = now; bytes = 0;
            return bps;
        },
    };
}
export function formatReceiveRate(bps) {
    if (bps == null) return "—";
    if (bps < 1000000) return `${Math.round(bps / 1000)} Kbps`;
    return `${(bps / 1000000).toFixed(1)} Mbps`;
}

// Storage may be disabled by the browser; login must still work in that case.
export function savedLogin(getStorage) {
    const keys = { username: "avm.login.username", password: "avm.login.password" };
    return {
        read(name) {
            try { return getStorage().getItem(keys[name]); } catch { return null; }
        },
        write(name, value) {
            try { getStorage().setItem(keys[name], value); } catch { /* storage unavailable */ }
        },
    };
}

export function inputModePreference(getStorage) {
    const key = "avm.input.trackpad";
    return {
        read() { try { return getStorage().getItem(key) === "true"; } catch { return false; } },
        write(enabled) { try { getStorage().setItem(key, String(enabled)); } catch { /* storage unavailable */ } },
    };
}
