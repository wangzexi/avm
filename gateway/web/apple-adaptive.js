import init, { Standard } from "./zdesk/zdesk_apple_adaptive.js";

export async function loadAppleAdaptive() {
    const { memory } = await init();
    return () => new AppleAdaptiveDecoder(new Standard(), memory);
}

// The decoder owns the previous framebuffer because Adaptive rectangles may
// depend on earlier updates. Never advertise CopyRect in the same session.
export class AppleAdaptiveDecoder {
    constructor(standard, memory) {
        this.failed = false;
        this.standard = standard;
        this.memory = memory;
        this.length = null;
        this.width = 0;
        this.height = 0;
    }

    decodeRect(x, y, width, height, sock, display) {
        try {
            return this.decode(x, y, width, height, sock, display);
        } catch (error) {
            this.failed = true;
            throw error;
        }
    }

    decode(x, y, width, height, sock, display) {
        const w = display.width, h = display.height;
        if (w <= 0 || h <= 0 || x + width > w || y + height > h) {
            throw new Error("Invalid Adaptive rectangle");
        }
        if (w !== this.width || h !== this.height) {
            this.standard.resize(w, h);
            this.width = w;
            this.height = h;
        }
        if (this.length === null) {
            if (sock.rQwait("Adaptive length", 4)) return false;
            this.length = sock.rQshift32();
            if (this.length > 64 * 1024 * 1024) throw new Error("Adaptive rectangle too large");
        }
        if (sock.rQwait("Adaptive data", this.length)) return false;
        const body = sock.rQshiftBytes(this.length, false);
        this.length = null;
        if (!this.standard.decode(x, y, width, height, body)) return true;
        const pixels = new Uint8Array(this.memory.buffer, this.standard.pixels(), w * h * 4);
        const rect = new Uint8Array(width * height * 4);
        for (let row = 0; row < height; row++) {
            const start = ((y + row) * w + x) * 4;
            rect.set(pixels.subarray(start, start + width * 4), row * width * 4);
        }
        display.blitImage(x, y, width, height, rect, 0, false);
        return true;
    }

    close() { this.standard.free(); }
}
