const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const path = require("node:path");
const test = require("node:test");

const aes = import(path.join(__dirname, "../gateway/web/novnc/core/crypto/aes128.js"));

test("AES-128 加密与 FIPS-197 附录 C.1 的向量一致", async () => {
    const { expandKey, encryptBlock } = await aes;
    const key = Buffer.from("000102030405060708090a0b0c0d0e0f", "hex");
    const out = encryptBlock(expandKey(key), Buffer.from("00112233445566778899aabbccddeeff", "hex"));
    assert.equal(Buffer.from(out).toString("hex"), "69c4e0d86a7b0430d8cdb78070b4c55a");
});

test("随机密钥和明文下与 OpenSSL 的 AES-128-ECB 一致", async () => {
    const { expandKey, encryptBlock } = await aes;
    for (let i = 0; i < 200; i++) {
        const key = crypto.randomBytes(16);
        const block = crypto.randomBytes(16);
        const cipher = crypto.createCipheriv("aes-128-ecb", key, null).setAutoPadding(false);
        const want = Buffer.concat([cipher.update(block), cipher.final()]);
        assert.deepEqual(Buffer.from(encryptBlock(expandKey(key), block)), want);
    }
});
