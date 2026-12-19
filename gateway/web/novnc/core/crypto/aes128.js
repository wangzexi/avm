// 纯 JS 的 AES-128 单块加密，只给 ARD 认证用：明文 HTTP 下没有 crypto.subtle。
const sbox = new Uint8Array(256);
{
    let p = 1, q = 1;
    do {
        p = p ^ ((p << 1) & 0xff) ^ (p & 0x80 ? 0x1b : 0);
        q ^= q << 1; q ^= q << 2; q ^= q << 4; q &= 0xff;
        if (q & 0x80) q ^= 0x09;
        const x = q ^ (q << 1 | q >> 7) ^ (q << 2 | q >> 6) ^ (q << 3 | q >> 5) ^ (q << 4 | q >> 4);
        sbox[p] = (x ^ 0x63) & 0xff;
    } while (p !== 1);
    sbox[0] = 0x63;
}
const xtime = (a) => ((a << 1) ^ (a & 0x80 ? 0x1b : 0)) & 0xff;

export function expandKey(key) {
    const w = new Uint8Array(176);
    w.set(key.subarray(0, 16));
    let rcon = 1;
    for (let i = 16; i < 176; i += 4) {
        let t = w.slice(i - 4, i);
        if (i % 16 === 0) {
            t = new Uint8Array([sbox[t[1]] ^ rcon, sbox[t[2]], sbox[t[3]], sbox[t[0]]]);
            rcon = xtime(rcon);
        }
        for (let j = 0; j < 4; j++) w[i + j] = w[i - 16 + j] ^ t[j];
    }
    return w;
}

export function encryptBlock(w, input) {
    const s = new Uint8Array(input);
    const addKey = (r) => { for (let i = 0; i < 16; i++) s[i] ^= w[r * 16 + i]; };
    addKey(0);
    for (let r = 1; r <= 10; r++) {
        for (let i = 0; i < 16; i++) s[i] = sbox[s[i]];
        const t = s.slice();
        for (let c = 0; c < 4; c++) for (let rw = 0; rw < 4; rw++) s[c * 4 + rw] = t[((c + rw) % 4) * 4 + rw];
        if (r < 10) {
            for (let c = 0; c < 4; c++) {
                const a = s.slice(c * 4, c * 4 + 4);
                const all = a[0] ^ a[1] ^ a[2] ^ a[3];
                for (let rw = 0; rw < 4; rw++) s[c * 4 + rw] = a[rw] ^ all ^ xtime(a[rw] ^ a[(rw + 1) % 4]);
            }
        }
        addKey(r);
    }
    return s;
}
