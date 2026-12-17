# Go 网关与分流

## 网卡与进程

运行中的子电脑只接一块 `VZFileHandleNetworkDeviceAttachment` 网卡，另一端是 Unix 数据报 socketpair。Go 网关从标准输入接收 socket 端点，在 gVisor 用户态栈内应答 DHCP 与网关 ARP，再把 TCP、UDP 和 DNS 交给集成的 sing-box。子电脑租约为 `10.77.0.2`，网关与默认 DNS 为 `10.77.0.1`。子电脑网卡不转发 IPv6、ICMP，Tailscale 节点自身的 IPv6 端口转发另见[隧道设计](tailnet-integration.md)。

选择文件句柄网卡与用户态 TCP/IP，比系统 NAT、桥接或 TAP 更容易把每条流量限在 AVM 的转发路径内，网关以普通进程运行。选择嵌入 sing-box，替代 AVM 手写的两跳 SOCKS5 实现，复用多协议、路由和 `detour` 串联，也省去本机 SOCKS 中转。网关与桌面进程分开，网关退出时由桌面进程在原 socketpair 上重启，网卡不变。没有可用网关时也没有备用网卡。

实现见 [网卡](../../vm-go/main.go)、[监督](../../vm-go/gateway.go)、[用户态网络](../../gateway/gateway.go)、[代理引擎](../../gateway/singbox.go)。[出口类型与例外](egress-policy.md)列出所有主电脑网络边界。

## 配置格式

默认只读 profile 下的 `singbox.json`。旧 `gateway.json` 不参与查找，删除当前文件也不会恢复旧文件中的配置。标准格式使用 AVM 预设的 `avm-guest` 入站，配置只能省略 `inbounds` 或留空。每个节点的 `server` 和远端 DNS 服务器都使用 IP 字面量，TLS 的 `server_name` 可以是域名。节点导入时的主电脑解析只用于节点端点。订阅提供节点，不导入其路由和 DNS 策略。

标准配置按 `route.rules` 和 `route.final` 选出站。省略默认出站时用保留的 `avm-block`。节点可通过 `detour` 串联，受校验的 `selector` 或 `urltest` 可在配置好的候选中选择。布局编译会展开完整的候选线路，避免在失败时少走一跳。放行直连只接受 AVM 的受限配置，不能把主电脑直连放进串联线路或作为择优候选。未知顶层功能、主电脑监听、TUN、外部插件、下载型规则集和主电脑 DNS 都不属于开放配置。相比直接开放完整 sing-box JSON，收紧配置能避免订阅或自发拨号功能扩大边界。页面按[网络线路设计](network-plan.md)生成并校验配置。

下面是使用文档保留地址的标准配置示意，`dns.final` 指向经同一代理线路的远端 DNS。实际配置需要替换为自己的节点与 DNS 端点。

```json
{
  "outbounds": [
    {"type": "socks", "tag": "main", "server": "192.0.2.10", "server_port": 1080}
  ],
  "route": {"final": "main"},
  "dns": {
    "servers": [
      {"type": "tcp", "tag": "remote", "server": "192.0.2.53", "detour": "main"}
    ],
    "final": "remote"
  }
}
```

旧格式 `chains` 保留用于旧文件。每条线路由一至四个节点串联，`active` 选择线路，`dns` 指定 IP 和端口。网关把选定的线路编译成串联的 sing-box 出站，TCP 和远端 DNS 都从最后一跳发起，DNS 用 TCP。它没有标准格式的流量分流或非 DNS UDP 转发。两种格式共用节点端点及 TLS 校验。格式、协议白名单和安全校验见 [config.go](../../gateway/config.go) 与 [standard.go](../../gateway/standard.go)。

## 流量识别和 DNS

标准 TCP 80/443 先读取首部，最多等 60 秒，优先用 HTTP Host 或 TLS SNI 匹配域名，读取超时会关闭连接。可转发但无法识别域名的流量仍可按 DNS 反向映射、IP、端口等匹配。网关不解密 TLS。标准格式 TCP 在用户态完成握手后选路，无法承诺所有失败都表现为 SYN 超时。旧格式普通 TCP 先从所选线路拨号，失败时不回 SYN-ACK。主动切换会终止旧 TCP、UDP 和进行中的 DNS；被动节点故障不会换到直连或另一条规则。

发往 TCP 或 UDP 53 的 DNS 查询由网关处理，使用策略选中的 DNS 传输，传输必须指定已有出站作为 `detour`。未配置 DNS 服务器时，标准格式把默认 TCP DNS 请求交给 `route.final` 指定的出站。禁止会因应答内容不合条件而交给后续上游的 DNS 规则。标准配置默认开启反向映射，保留用户的显式配置。HTTPS/SVCB 查询得到空应答，其他应答中这两类记录也会被滤掉。`host` 是子电脑网卡上的本地名字，`ts.net` 在本地网络走主电脑时有独立规则，详见[出口总表](egress-policy.md)。应用自带加密 DNS 会让网关缺少部分反向映射，实际仍按可识别的域名和地址匹配。UDP 与 QUIC 见 [UDP 分流](udp-egress.md)。

实现见 [TCP](../../gateway/route_tcp.go)、[DNS](../../gateway/dns.go)、[标准策略](../../gateway/standard.go)。测试包括 [网络数据面](../../gateway/gateway_test.go)、[多跳故障](../../gateway/chain_test.go)和[两种入口的分流](../../gateway/routing_policy_test.go)。

## Tailscale MagicDNS 搜索域

「本地网络」走主电脑直连时，网关异步枚举主电脑的 `100.64.0.0/10` 接口地址，通过现有 `avm-lan-dns` 传输向 `100.100.100.100:53` 发出 PTR 查询，从 `<主机名>.<tailnet>.ts.net.` 提取合法的 DNS 后缀。单轮最多等待 2 秒，未找到后每 60 秒重试，找到后每 10 分钟复核。重新登录后可以发现新的 tailnet，复核失败会清除搜索域。

PTR 复用网关已经授权的 Tailscale 解析器，也能适配主电脑上不同的 Tailscale 安装形态。使用 Tailscale CLI 需要额外启动进程，使用 LocalAPI 依赖安装形态提供的访问入口和权限，手动填写则会增加一个需要随登录状态维护的设置。

网关在 DHCP Offer 和 ACK 中用 option 15 和 [RFC 3397](https://www.rfc-editor.org/rfc/rfc3397.html) 的 option 119 下发同一个域。子电脑取得或续租时应用搜索域，系统解析器因而能将短名补全为 `ts.net` 内的完整名。租约仍为 3600 秒。「本地网络」切到代理节点或阻断时，网关立即清除搜索域，后续 DHCP 回复省略这两个选项，因为完整名的专用解析路径已撤销。[搜索域发现](../../gateway/magic_dns.go) · [DHCP](../../gateway/dhcp.go) · [出口授权](egress-policy.md)

## 应用、切换与观察

线路页将布局编译为标准配置，经网关校验后原子保存。网关每 500 毫秒检查文件是否变化，启动新实例，切换时取消旧实例并断开原连接。采用重建实例可以让路由、DNS 缓存和节点拓扑一同更新，生命周期比只切换 selector 更清楚。编译成相同策略的修改只更新状态，避免改备注或更新未使用节点时断开连接。

启动时配置缺失或无效，网关应答本地网络协议并阻断需要出站的流量。运行中删除配置则切为阻断，替换配置解析失败、启动失败或旧格式探测失败则继续使用此前成功加载的策略。标准格式允许用户主动配置阻断，`avm-gateway check` 只验证能加载。旧格式还要经所选线路探测 DNS。需要连通性确认时，`avm network proxy apply` 在子电脑内实测，失败后尝试恢复旧配置并确认，发现并发改动则尊重其他写入。界面自动保存与 CLI 整份应用共用配置锁。

`gateway-status.json` 以私有文件发布实际加载的哈希、心跳和择优分组当前成员。设置页用哈希确认策略生效后，从子电脑采样各规则的测试站点。待保存的图可由主电脑上的 `avm-gateway measure` 用候选配置独立探测，不改变当前网关。探测成功说明样本可达，无法推断所有节点、目的地和应用协议均正常。

实现见 [热加载](../../gateway/main.go)、[状态](../../gateway/status.go)、[应用配置](../../vm-go/cmd/avm/proxy_cli.go)和[线路探测](../../vm-go/routing_probe.go)。旧文件忽略与删除阻断见 [profile_test.go](../../vm-go/internal/profile/profile_test.go) 和 [status_test.go](../../gateway/status_test.go)。断开与重载参考 [reload_test.go](../../gateway/reload_test.go) 和 [proxy_cli_test.go](../../vm-go/cmd/avm/proxy_cli_test.go)。实机休眠与唤醒期间的表现、真实节点的多跳兼容性须按实际环境验收。
