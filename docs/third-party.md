# 第三方依赖

AVM 按根目录的 GPL-3.0 许可证发布，Go 网关链接 sing-box。macOS 提供 Virtualization、AppKit、WebKit 等系统框架。发行包不包含 Tart、IPSW 或子电脑磁盘。Tart 如用于独立开发验证，仍以外部程序运行。

下表登记主要模块及规则数据。实际 Go 版本以两个 `go.mod` 为准。CI 发版用 [collect-notices.py](../scripts/collect-notices.py) 记录构建所用的 Go 模块版本，复制各模块的许可与声明文件，缺材料则失败。这一步检查文件存在，完整的许可证合规审计仍需单独完成。[发行流程](release.md)

## 子电脑进程与启动器

| 依赖 | 版本 | 许可证 | 用途 |
| --- | --- | --- | --- |
| github.com/Code-Hex/vz/v4 | v4.0.0-20261123071726-0ec4d9e82d53 | MIT | 调用 Virtualization.framework |
| github.com/egoist/mygo | v0.9.2 | MIT | Go 启动器窗口 |
| github.com/ebitengine/purego | v0.11.3 | Apache-2.0 | macOS 框架桥接 |
| github.com/go-text/typesetting | v0.3.5 | Unlicense OR BSD-3-Clause | MyGo 排版 |
| golang.org/x/crypto | v0.57.0 | BSD-3-Clause | AVM 的 SSH agent 与公钥处理 |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause | APFS 克隆等系统调用 |
| golang.org/x/mod | v0.43.0 | BSD-3-Clause | Go 模块工具 |
| golang.org/x/image | v0.46.0 | BSD-3-Clause | MyGo 间接依赖 |
| golang.org/x/net | v0.59.0 | BSD-3-Clause | MyGo 间接依赖 |
| golang.org/x/text | v0.43.0 | BSD-3-Clause | MyGo 间接依赖 |
| github.com/willscott/go-nfs | v0.1.0（本仓库 `third_party/go-nfs`，有改动） | Apache-2.0 | 文件共享的 NFSv4 服务，改动见该目录的 `AVM-CHANGES.md` |
| github.com/go-git/go-billy/v5 | v5.9.2 | Apache-2.0 | NFS 文件系统接口 |
| github.com/willscott/go-nfs-client | v0.0.0-20261119163802-435f28074572 | BSD-2-Clause | NFS XDR 编码 |
| github.com/rasky/go-xdr | v0.0.0-20170124162913-1a41d1a06c93 | ISC | NFS XDR 解码 |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | NFS 文件句柄 |
| github.com/hashicorp/golang-lru/v2 | v2.0.7 | MPL-2.0 | NFS 文件句柄缓存 |

## Go 网关

| 依赖 | 版本 | 许可证 | 用途 |
| --- | --- | --- | --- |
| github.com/sagernet/sing-box | v1.13.14 | GPL-3.0-or-later | 嵌入的代理、路由和 DNS 核心 |
| github.com/miekg/dns | v1.1.72 | BSD-3-Clause | DNS 消息编解码 |
| github.com/sagernet/sing | v0.8.12 | GPL-3.0-or-later | sing-box 基础库 |
| github.com/sagernet/gvisor | v0.0.0-20250811.0-sing-box-mod.1 | Apache-2.0 | 用户态 TCP/IP 栈 |
| github.com/sagernet/tailscale | v1.92.4-sing-box-1.13-mod.7 | BSD-3-Clause | WireGuard 隧道、ACL 与 Tailscale 登录 |
| github.com/sagernet/quic-go | v0.59.0-sing-box-mod.4 | MIT | QUIC 支持，网关端到端测试也直接使用 |
| go4.org/netipx | v0.0.0-20231129151722-fdeea329fbba | BSD-3-Clause | Tailscale 测试的 IP 地址集合 |
| github.com/go-json-experiment/json | v0.0.0-20260214004413-d219187c3433 | BSD-3-Clause | Tailscale 间接依赖 |

## 网页远程桌面

| 依赖 | 版本 | 许可证 | 用途 |
| --- | --- | --- | --- |
| [coder/websocket](https://github.com/coder/websocket) | 1.8.14 | ISC | 网页远程桌面的 WebSocket 连接 |
| [noVNC](https://github.com/novnc/noVNC/releases/tag/v1.7.0) | 1.7.0 | MPL-2.0，个别文件沿用 BSD | 浏览器 RFB 客户端，附带源码、作者与许可证。`core/crypto/aes.js` 已改用 `aes128.js`（AVM 自写的纯 JS AES-128），原因见[不用 HTTPS](design/remote-access.md#不用-https)；`core/rfb.js` 增加自适应画面解码器接口，`core/websock.js` 统计接收字节，`core/util/cursor.js` 控制指针显示 |
| [zDesk](https://github.com/andrewtheguy/zdesk) | a7cf947 | MIT | 复用苹果屏幕共享自适应画面解码器，源码位于 `third_party/zdesk-apple-adaptive`；浏览器包位于 `gateway/web/zdesk` |
| [wasm-bindgen](https://github.com/wasm-bindgen/wasm-bindgen) | 0.2.114 | MIT 或 Apache-2.0 | 生成自适应解码器的网页绑定，许可证随网页资源提供 |
| [pako](https://github.com/nodeca/pako) | 1.0.3（noVNC 的 ES 模块版） | MIT | noVNC 内部使用的压缩库 |

## 规则包和图标

更新脚本从 SagerNet 的 `rule-set` 分支取数据，网关只使用随构建嵌入的文件。表中的日期和提交是仓库原有的导入记录，发版重新拉取时会变化。[规则嵌入](../gateway/rules.go) · [更新脚本](../scripts/update-rules.sh)

| 文件或素材 | 来源 | 许可证 | 用途 |
| --- | --- | --- | --- |
| `geosite-cn.srs` | SagerNet/sing-geosite，原记录 `2e7430fc` | GPL-3.0，数据来自 MIT 的 v2fly/domain-list-community | 中国大陆域名 |
| `geosite-category-ai-!cn.srs` | SagerNet/sing-geosite，原记录 2026-12-08 | 同上 | 兼容旧配置的 AI 服务域名 |
| `geosite-openai.srs`、`geosite-google-deepmind.srs`、`geosite-anthropic.srs`、`geosite-xai.srs` | SagerNet/sing-geosite，原记录 2026-12-15 | 同上 | ChatGPT、Gemini、Claude、Grok 域名 |
| `geosite-google.srs`、`geosite-youtube.srs`、`geosite-apple.srs`、`geosite-microsoft.srs`、`geosite-github.srs`、`geosite-telegram.srs`、`geosite-twitter.srs`、`geosite-netflix.srs` | SagerNet/sing-geosite，原记录 2026-12-16 | 同上 | 目标库的常见网站 |
| `geoip-cn.srs` | SagerNet/sing-geoip，原记录 `66c864fc` | 构建脚本 GPL-3.0，MaxMind GeoLite2 数据 CC BY-SA 4.0，需署名 | 中国大陆 IP 地址 |
| `zap`、`ban`、`loader-circle` | lucide-icons/lucide | ISC | 线路页内联图标 |
