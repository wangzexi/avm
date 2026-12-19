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
    let x = .5, y = .5, touch = null, pair = null, buttons = 0, drag = false, lastTap = null, dragTimer = null;
    const clamp = n => Math.max(0, Math.min(1, n));
    const mask = () => buttons | (drag ? 1 : 0);
    const cancelTimer = () => { if (dragTimer !== null) clearTimeout(dragTimer); dragTimer = null; };
    const startDrag = () => {
        cancelTimer();
        if (!touch || !touch.double || pair || drag) return;
        drag = true;
        send(x, y, mask());
    };
    const endDrag = () => {
        cancelTimer();
        if (drag) { drag = false; send(x, y, mask()); }
    };
    return {
        position() { return { x, y }; },
        start(id, clientX, clientY) {
            const now = Date.now();
            if (pair) return false;
            if (touch) {
                pair = { points: new Map([[touch.id, { x: touch.x, y: touch.y, distance: touch.distance }],
                    [id, { x: clientX, y: clientY, distance: 0 }]]), started: touch.started,
                    valid: now - touch.started <= 250 && !touch.held && touch.distance < 8 && !buttons && !drag };
                cancelTimer();
                endDrag();
                lastTap = null;
                return true;
            }
            const isDouble = !!lastTap && now - lastTap.time <= 400 &&
                Math.hypot(clientX - lastTap.x, clientY - lastTap.y) <= 35 && !buttons;
            touch = { id, x: clientX, y: clientY, startX: clientX, startY: clientY,
                distance: 0, held: buttons !== 0, started: now, double: isDouble };
            if (isDouble) dragTimer = setTimeout(startDrag, 120);
            return true;
        },
        move(id, clientX, clientY, width, height) {
            if (pair) {
                const point = pair.points.get(id);
                if (point) { point.distance += Math.hypot(clientX - point.x, clientY - point.y); point.x = clientX; point.y = clientY; }
                return;
            }
            if (!touch || touch.id !== id || width <= 0 || height <= 0) return;
            const dx = clientX - touch.x, dy = clientY - touch.y;
            touch.distance += Math.hypot(dx, dy);
            if (touch.double && touch.distance >= 4) startDrag();
            x = clamp(x + dx / width); y = clamp(y + dy / height);
            touch.x = clientX; touch.y = clientY;
            send(x, y, mask());
        },
        end(id, cancelled = false) {
            if (pair) {
                const point = pair.points.get(id);
                if (!point) return;
                if (cancelled || point.distance >= 8) pair.valid = false;
                pair.points.delete(id);
                if (touch?.id === id) touch = null;
                if (pair.points.size === 0) {
                    if (pair.valid && Date.now() - pair.started <= 600) { send(x, y, buttons | 4); send(x, y, buttons); }
                    pair = null;
                }
                return;
            }
            if (!touch || touch.id !== id) return;
            if (touch.double) {
                if (!cancelled && !drag && touch.distance < 8) startDrag();
                endDrag();
                lastTap = null;
            } else if (!cancelled && !touch.held && !buttons && touch.distance < 8) {
                send(x, y, 1); send(x, y, 0);
                lastTap = { time: Date.now(), x: touch.startX, y: touch.startY };
            } else {
                lastTap = null;
            }
            touch = null;
        },
        button(buttonMask, down) {
            buttons = down ? buttons | buttonMask : buttons & ~buttonMask;
            if (touch && down) { touch.held = true; touch.double = false; cancelTimer(); }
            send(x, y, mask());
        },
        wheel(wheelMask) { send(x, y, mask() | wheelMask); send(x, y, mask()); },
        cancel() {
            cancelTimer(); touch = null; pair = null; lastTap = null;
            if (buttons || drag) { buttons = 0; drag = false; send(x, y, 0); }
        },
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
