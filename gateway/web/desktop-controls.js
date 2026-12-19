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
                const mode = desired ? (active ? "update" : "enable") : "disable";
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
        resize(size) {
            if (!desired) return;
            pending = size;
            return flush();
        },
    };
}
