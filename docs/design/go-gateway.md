# Go 网关 + sing-box:严格隔离的网络设计

状态:网关已实现并通过单元测试(2026-11-28);尚未接入应用界面,也未在真实 VM 上验证。取代 `proxy-network.md` 中手写两跳 SOCKS5 的部分。

## 目标

VM 的网络必须严格隔离,不经过宿主机网络栈。

精确表述(不要夸大):VM 没有任何二层或三层路径到达宿主网络栈;网关进程唯一由宿主发起的
连接,是去往第一跳代理端点的那一条。第一跳本身必然经宿主网卡出去,这是物理事实。

## 架构

    macOS VM ──以太网帧──▶ Go 网关(avm-vm 子命令) ──▶ gvisor 栈 ──▶ sing-box(嵌入) ──▶ 第一跳代理
      网卡始终 up           DHCP/ARP 自答               还原 TCP/DNS     指定出口,没有 direct

- Go 网关负责:帧收发、DHCP、ARP、用户态 TCP/IP,把每条流和 DNS 查询交给嵌入的 sing-box,链路由 `detour` 决定。
- sing-box 作为库链接进网关。项目整体按 GPL-3.0 开源(用户已决定),所以不再需要独立进程,
  网关也不在宿主机上监听任何地址。
- 网关是 `avm-vm` 拉起并监督的子进程,崩溃后在同一 socketpair 上重启,VM 网卡不断。
- 嵌入需锁定 sing-box 版本和构建标签,只开用到的协议。

## 现状核对(2026-11-27)

- `vm-go/main.go:129` 创建 `AF_UNIX/SOCK_DGRAM` socketpair;`:314` 只用 `NewFileHandleNetworkDeviceAttachment`。
- 全仓库没有 NAT、Bridged、vmnet。`nic == nil` 时 VM 根本没有网卡,同样是阻断。
- 需继续核对:网关的拉起与监督方式,以及宿主侧 vsock 处理是否会代 VM 转发 socket 或取 URL。

## 泄漏向量表

| 向量 | 封堵方式 | 测试 |
|---|---|---|
| VZ 层出现第二块网卡或 NAT 回退 | 只允许一块文件句柄网卡;代码里不出现 NAT/Bridged;加单元测试断言设备数为 1 | 构造配置后断言 |
| vsock、共享目录被当作网络通道 | 它们不是网络路径;vsock 宿主侧不得转发 socket 或代取 URL | 代码审查加测试 |
| 网关 IP `10.77.0.1` 被映射到宿主 localhost | 网关地址只在用户态栈内,不 bind 宿主任何地址;禁止 gvisor-tap-vsock 式的 host-gateway 映射 | 来宾访问 10.77.0.1 的各端口,宿主侧无连接 |
| ICMP | 丢弃 | 来宾发 ping,宿主侧无包 |
| 非 DNS 的 UDP、QUIC | 只经分流规则选中的出站转发,带不动就丢弃(见 [udp-egress.md](udp-egress.md)) | `gateway/route_udp_test.go` |
| IPv6 | 不回 RA、不响应 DHCPv6,丢弃 IPv6 帧。理由是简单且避免 happy-eyeballs 延迟;封闭 socketpair 上本无其他出口 | 来宾无全局 IPv6 地址 |
| sing-box 隐式 direct | 配置里没有 `direct` 出站;`route.final` 指向链出口;每个 DNS server 必须带 `detour` | 配置校验器拒绝含 direct 的配置 |
| sing-box 自发拨号的功能 | 关闭 `ntp`、远程 rule-set 下载、clash_api 的 UI 下载、`geoip/geosite` 在线更新 | 校验器白名单:只允许已知字段 |
| 订阅导入带来 direct 规则 | 导入只取节点和出站定义,丢弃订阅里的 `route`、`dns`;路由由我们生成 | 导入含 direct 的订阅,结果配置不含 direct |
| 代理主机名经宿主 DNS 解析 | 第一跳必须是数字 IP,或导入时解析一次并固定。第二跳主机名是否由 sing-box 本地解析,须实测 | 宿主侧 `tcpdump port 53`,来宾访问期间不应有宿主 DNS 查询 |
| 网关在宿主上多出监听口 | 嵌入后不监听任何宿主地址 | 网关运行时 `lsof -iTCP -sTCP:LISTEN` 无新增 |

## 复用现有实现的注意

gvisor-tap-vsock(Go + gvisor,带 DHCP 和 DNS,能接 VZ 文件句柄网卡)可参考,但其用途就是转发到宿主:
内建 DNS、host-gateway 映射、端口转发、ICMP 转发。全部不能要,拨号器换成 sing-box。
是否复用代码要先看许可证(Apache-2.0),按 AGENTS.md 登记到 `docs/third-party.md`。

## 断链语义(已确定)

代理断了:网卡保持 up,DHCP 与 ARP 照常,新连接与 DNS 超时,不回 RST 与 ICMP,VM 无感知。
已建立的连接静默挂住,恢复后若对端未超时可继续。界面显示链路状态。

## 运行时切换出口(已确定)

VM 不重启、网卡不断、IP 不变。流程:

1. 预检新链路(连通加 DNS 经链解析)。不通则中止,旧链路继续用。
2. 预检通过后,把出口切到新链路,同时关闭网关里所有现存 TCP 流和进行中的 DNS 查询。
3. 新连接和新 DNS 查询立刻走新链路。

旧连接直接全断,不做 drain,所以同一时刻不会有两个出口并存。已建立连接无法从旧出口迁到新出口(对端会话与出口 IP 绑定),这是原理限制。

主动切换时对旧连接发 RST,让应用立刻重连;链路被动断开(代理挂了)仍按上面的断链语义静默处理,避免触发来宾的联网检测。

实现:配置里只有一个 `exit` 选择器,所有候选链路都在生成配置时校验过,没有 `direct`;切换是改选择器当前项加关闭现存流,不重载配置。DNS 用真实解析,不用 fake-ip,切换后新查询自然经新链路。

## 实现中的决定(2026-11-28)

- **没有 selector,每次变更重建 sing-box 实例。** 配置变化时生成新实例、预检,通过后整体替换并关闭旧实例。
  比 selector 加 `interrupt_exist_connections` 少一层状态,行为也和「旧连接全断」一致。
- **所有跳的 server 必须是 IP 字面量,DNS 上游也是。** 这样 sing-box 永远不会用宿主机的解析器。
  订阅里的域名节点由 AVM 在导入时解析并固定。第二跳域名是否在宿主解析的问题因此不再存在。
- **网关不用 sing-box 的 route 和 dns。** 每条 TCP 流和 DNS 查询都直接对链尾出站 `exit` 发起拨号,
  根本不经过路由。配置文件里没有 route、dns、inbound 字段(未知字段会被拒绝)。
- **DNS 走 TCP 经链发往配置的上游**,来宾查询的目的地址无论是什么都由该上游回答。
- **先拨号再握手。** 来宾的 SYN 到达后,网关先经链拨号,成功才回 SYN-ACK;失败则不回任何包。
  拨号期间重传的 SYN 被去重。切换发生在拨号途中时,该次拨号作废。
- **拒绝的目的地:** 网关自己的地址、回环、组播、广播、0.0.0.0/8。
- **接口:** `avm-gateway <config.json> <guest-mac>`,来宾网卡的 socketpair 在 stdin,
  与现有 `vm-go -gateway` 的调用约定相同,所以 `-gateway <路径> -proxy <config.json>` 即可替换 Rust 网关。
  配置文件按修改时间轮询(500ms),通过校验和预检才会生效,否则保持旧链路并在 stderr 报原因。

### 配置文件

```json
{
  "dns": "1.1.1.1:53",
  "active": "main",
  "chains": {
    "main": [
      {"type": "socks", "server": "192.0.2.10", "server_port": 1080},
      {"type": "socks", "server": "198.51.100.7", "server_port": 1080}
    ]
  }
}
```

允许的出站类型:socks、http、shadowsocks、vmess、vless、trojan、hysteria2、tuic。
每跳通过上一跳拨号。禁止字段:tag、detour、bind_interface、domain_resolver 等能绕开链或指定宿主网卡的字段。

## 接入应用(2026-11-28)

- 启动器"打开桌面"和新命令 `avm -root <profile> start` 走同一段代码:以 `-gateway avm-gateway -proxy <profile>/gateway.json` 启动 VM 进程。
  没有 gateway.json 时网关照样运行,来宾有网卡没有出口。
- (2026-12-08 起这两个入口已删除,线路页「应用」沿用同一校验)启动器和 VM 窗口曾先运行 `avm-gateway check <候选文件>`(校验并经链做一次 DNS 探测),
  通过后原子替换 `<profile>/gateway.json`;运行中的网关发现文件变化后自行切换,VM 不重启。
- Rust 的 `avm-ssh-link` 和 `avm-chain` 不再被启动器或 VM 进程调用。

## 开发用输入通道

环境变量 `AVM_DEV_INPUT=1` 时,VM 进程在 `<profile>/input.sock`(0600)上接受 `key <keycode> [flags]` 与 `click <x> <y>`,
在进程内把事件直接交给来宾视图。用途是在宿主锁屏、无人值守时自动走完 macOS 设置向导和界面测试;事件不会进入宿主的其他应用或锁屏界面。
未设置该变量时不创建 socket。截图用 `screencapture -l <窗口号>`,宿主锁屏时同样可用。

## 验收(隔离测试排第一)

1. 来宾访问宿主局域网地址、私网地址、10.77.0.1 各端口,同时在宿主观察网关的 socket(`lsof`、`nettop`)和宿主 53 端口:只允许出现去往第一跳代理端点的连接。
2. 停掉代理:来宾对裸 IP `curl` 必须失败,且来宾从未看到宿主公网 IP。
3. 来宾 DHCP 拿到地址,DNS 经链解析,一条 HTTPS 经链出去,出口 IP 为链的出口。
4. 杀掉网关进程:VM 进程与网卡不变,网关重启后恢复。

需要 root 的观察步骤(tcpdump)写进报告交给用户手动执行,遵守 AGENTS.md 红线。

## 原型范围

在独立目录验证 L2 → gvisor → 嵌入 sing-box 这一段。测试只用 socketpair、回环和本工程的假服务,
不改宿主网络配置。

**到宿主机的唯一例外(2026-12-08,用户要求)。**来宾内名字 `host` 由网关解析为 10.77.0.254,发往该地址的 TCP 中继到宿主的回环接口(127.0.0.1,失败再试 ::1),不经代理链,也不开放局域网、tailnet 或其他私有地址,不支持 UDP。代价:宿主上只监听回环、往往无认证的服务对来宾可见;宿主若有本地代理端口,来宾可借它绕开线路。备选方案是镜像宿主端口到来宾 localhost,会与来宾自己的端口冲突,未采用。

(Rust 的 `core/ssh-link` 已于 2026-12-08 删除,下文对它的比较仅作历史记录。)
