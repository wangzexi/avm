# 子电脑加入 Tailscale 网络

「互联互通」里的 Tailscale 开关默认关闭。开机时启用后，网关以独立的 `avm-<子电脑 MAC 后八位>` 节点身份加入网络。主电脑浏览器完成登录。关闭开关保留登录身份。退出登录则关闭开关并清除本 profile 的身份。在线时先请求控制面注销，离线时记录请求，网关下次运行时清除身份，旧设备可能仍在后台列表。状态目录 `tailnet/` 权限为 0700，包含登录链接的状态文件权限为 0600。常规状态命令不返回登录链接。[网关生命周期](../../gateway/tailnet_runtime.go) · [界面与 CLI 状态](../../vm-go/internal/profile/tailnet.go)

## 用户态接入

复用 sing-box 固定的 Tailscale fork 的 WireGuard、控制面、ACL 和状态机，数据面使用 AVM 的 gVisor 栈。引擎使用内存 TUN 与空的系统路由、DNS 配置器。构建标签关闭上游 PeerAPI 服务、端口映射、远程调试、门户探测和系统代理自动发现。网关在恢复身份前安装收包处理器，从 ACL 后、地址改写前接管解密包。ICMP、分片和带扩展头的 IPv6 入站包在这里丢弃，栈的回包交回 WireGuard。

备选的 sing-box endpoint 会把节点目的地址改写成回环。当前 tsnet 提供的接管点晚于身份恢复。选在 WireGuard 的 ACL 后接管，可在连接建立前保留原始目的地址，以区分节点端口与出口流量。[启动与配置](../../gateway/tailnet_node.go) · [内存栈与包分类](../../gateway/tailnet_stack.go) · [构建标签](../../scripts/gateway-tags)

## 端口与出口

- **访问节点端口。** 获准的 IPv4 或 IPv6 TCP、UDP 流量转给子电脑 IPv4 网卡上的同一端口。屏幕共享与远程登录用子电脑的系统服务。
- **经子电脑上网。** 启用 Tailscale 后默认申请出口，需两族默认路由均获后台批准后才允许转发。关闭出口撤销申请并终止活动的出口连接。转发支持 IPv4 TCP 和 TCP/UDP 53 的 DNS。其他出口 UDP 丢弃，IPv6 出口 TCP 回 RST、UDP 丢弃。流量使用子电脑相同的入站标记、源地址和当前配置，沿用[网关分流](go-gateway.md)。匹配已配置的主电脑直连或本地网络时，仍要通过主电脑地址与保留地址检查。拒绝主电脑接口地址、回环与 `host` 中继，地址枚举失败时阻断。直连还复查最终目的地址。
- **客户端系统 DNS。** 通过 TCP/UDP 53 或节点 TCP 1 上识别的 PeerAPI HTTP DNS 请求使用相同 DNS 策略。识别为 Peer DNS 时检查出口 ACL 和控制面下发的 DNS 过滤清单。其余 TCP 1 流量按普通子电脑端口重新校验 ACL 后处理。直连 DNS 即使复用 socket，每次仍检查上游地址。主电脑的 Tailscale 解析器地址处于出口的保留地址范围。
- **隧道承载。** Tailscale 控制面、DERP、WireGuard 打洞和外层传输使用主电脑现有网络。节点端口、Tailscale 出口的实际负载只走上述处理，子电脑主动访问其他 Tailscale 设备依赖已配置的本地网络路径，例如经主电脑已有的 Tailscale 连接。子电脑没有通过这个独立节点向 tailnet 主动拨号的路径。

实现见[出口与端口](../../gateway/tailnet_flow.go)、[Peer DNS](../../gateway/tailnet_peer_dns.go)、[主电脑直连检查](../../gateway/tailnet_egress.go)。已测边界和待实测场景见[出口总表](egress-policy.md)与[人工验收](../testing.md)。
