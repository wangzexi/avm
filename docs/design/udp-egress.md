# 子电脑的 UDP 分流

子电脑网卡的非 DNS UDP 和 TCP 交给同一个 sing-box 路由器。规则选中的出站或串联的某一层无法承载 UDP 时丢弃，不切换到其他规则或直连。切换策略也会断开旧 UDP 会话。保留「只传 DNS」会阻断本可经线路转发的 QUIC、NTP 和 WebRTC。在启动时一次性判断 UDP 能力也不够，因为不同目的地可能使用不同线路。

UDP 443 最多读取 8 个包、等 5 秒提取 QUIC 握手的域名。取到域名才路由，避免浏览器改用 QUIC 后从「其他」线路出去。取不到就丢弃，支持回退的客户端可自行改用 TCP。一律丢弃 UDP 443 更简单，但会放弃线路已有的 QUIC 能力。UDP 会话空闲 5 分钟后回收，避免仍在使用的 QUIC 流因后续包不含域名而过早失去会话。

「UDP」目的地用于网站规则之后剩余的 UDP，例如部分 WebRTC 和 NTP 流量。默认跟 Claude 等目的地同一行，可以分行选择线路或阻断。无论它放在哪一行，都排在网站规则之后，免得抢走按域名匹配的 QUIC。此目的地没有自己的 DNS 规则和测速网站。

主电脑直连与本地网络的范围见[出口总表](egress-policy.md)。`host` 回环中继只有 TCP。旧 `chains` 格式和 Tailscale 出口节点都不转发非 DNS UDP，Tailscale 节点自身的 UDP 端口转发仍可用。网关丢包时不主动发 ICMP。

实现见 [route_udp.go](../../gateway/route_udp.go)和[规则编译](../../vm-go/internal/plan/compile.go)。[UDP 测试](../../gateway/route_udp_test.go)覆盖选中出站无法转发时丢弃、QUIC 域名分流和策略切换时结束会话。 [分行编译测试](../../vm-go/internal/plan/plan_test.go)中的 `TestPlanUDPRowBlocksAndComesAfterTheSiteRules` 校验规则顺序。真实节点能否传递 STUN、QUIC 或 NTP 需要实机验证。
