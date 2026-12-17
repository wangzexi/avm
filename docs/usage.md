# avm 使用说明(开发版)

avm 运行一台 macOS 虚拟机。来宾的网络只经你配置的代理链出去;链路断了就断网,不会回退到宿主机网络。

下文用两个变量:

```sh
R="$HOME/.avm-dev"                              # 开发数据目录
A="$R/AVM-Go.app/Contents/MacOS"                # 编好的程序
P="$R"                                          # 开发版子电脑的目录
```

## 1. 构建

```sh
scripts/build-go-vm.sh "$R/AVM-Go.app"
```

产物都在 `AVM-Go.app/Contents/MacOS`,包括:

- `avm`:启动器;
- `avm-vm-go`:VM 进程;
- `avm-gateway`:网关,内嵌 sing-box。

## 2. 安装一台 VM

打开 avm，在创建页确认用户名、输入至少 4 位的密码（macOS 的要求），再开始安装。下载或安装中断后，重试时重新输入密码。也可以在终端运行 `"$A/avm" -root "$P" create`，它会提示输入并关闭回显。通过管道传入时，命令会读取标准输入的第一行。

已经有 IPSW 时可以用底层安装命令，需从标准输入提供一行密码：

```sh
mkdir -p -m 700 "$P"
提供密码的命令 | "$A/avm-vm-go" -root "$P" -install /path/to/UniversalMac_xx_Restore.ipsw
```

默认使用 50 GiB 的稀疏虚拟磁盘，推荐 4 核和 8 GiB 内存，宿主资源较少时会下调。已有安装包时需要 30 GB 空闲空间，需要下载安装包时需要 50 GB。

新创建的子电脑首次启动会创建账号、安装 Agent、打开自动登录以及 macOS 自带的「远程登录」和「屏幕共享」。屏幕共享还需要录屏和模拟输入两项权限，在首次自动重启时写入；重启完成前连上会看到黑屏。旧的手动安装流程仍可用，需要安装 Agent 的子电脑可以用以下方式启动：

```sh
"$A/avm-vm-go" -root "$P" -bootstrap-agent
```

在来宾里完成设置向导,然后打开终端运行:

```sh
bash "/Volumes/My Shared Files/avm Guest Agent/install-guest-agent.sh"
```

装好后,宿主机执行 `"$A/avm" -root "$P" exec -- /usr/bin/sw_vers` 能返回版本号,就说明 Agent 可用。

### 屏幕共享和 SSH

在「互联互通」里启用并登录 Tailscale。在同一个 tailnet 上有访问权限的手机或电脑，可以用屏幕共享客户端或 SSH 连接子电脑的 Tailscale 节点名或地址。另一台 Mac 可在「屏幕共享」里输入该地址。登录用本机的用户名和安装时设置的密码。AVM 不保存这个密码：要改就在子电脑的系统设置里改，忘了只能重装子电脑。以前创建的子电脑可在来宾的「系统设置 → 通用 → 共享」里自行打开这两项服务。

在宿主机上可直接运行 `avm ssh`，或用 `avm ssh -t -- top` 传 SSH 选项和远程命令。子电脑需已开机并登录，且「本电脑 AI 可以操作子电脑」需打开。AVM 自动生成密钥并给子电脑授权，不用输密码。需要给其他 SSH 工具使用时，运行 `avm ssh-config` 并把打印的 `Host avm` 段放在 `~/.ssh/config` 的通配规则之前，然后用 `ssh avm`。

### 免登录、不锁屏

avm 虚拟机靠宿主机的登录保护,自己应当开机直接进桌面、永不锁屏。装好 Agent 后在宿主机执行一次(会询问来宾管理员密码):

```sh
scripts/prepare-template.sh "$A/avm" "$P"
```

它打开自动登录、关掉锁屏和屏幕保护,同时做好下一节的模板准备。已经在用的虚拟机也可以直接运行。

## 2b. 从模板克隆(几秒完成,首次开机自动换身份)

装好一台 VM、走完设置向导、装好 Agent 之后,可以把它作为模板,之后的新 VM 直接克隆出来。

准备模板(上一节执行过就不用重复;模板 VM 要开着并且已登录):

```sh
scripts/prepare-template.sh "$A/avm" "$R/<模板>"
```

除了关掉登录和锁屏,这一步还把 `scripts/guest-personalize.sh` 以 root 身份装进来宾的 `/Library/Application Support/avm/personalize`,并加一条 sudo 规则:只允许免密运行这一个脚本。做完后把模板关机。

克隆(模板必须关机;新目录必须和模板在同一个 APFS 卷上):

```sh
mkdir -m 700 "$R/<新VM>"
"$A/avm-vm-go" -root "$R/<新VM>" -clone-from "$R/<模板>"
```

- 磁盘和辅助存储用 APFS 克隆复制,几乎不占额外空间,直到两边内容分叉。
- 宿主为克隆生成新的机器标识(序列号和硬件 UUID 都会变)和新的随机 MAC。
- 克隆目录里会留一个 `personalize-pending` 标记。第一次开机、Agent 就绪后,VM 进程自动运行个性化脚本:随机改电脑名和主机名,删除 SSH 主机密钥,清空用户缓存,重建 Spotlight 索引。成功后删除标记,失败就保留标记,下次开机再试。日志里会出现 `personalized guest: identity: Mac-XXXXXX`。
- 克隆会继承模板的账户、密码和已装软件。登录钥匙串等用户数据不会重置;模板里不要登录 Apple ID,也不要存放个人数据。

## 3. 代理配置 `singbox.json`

VM 窗口标题栏右侧的齿轮打开设置（网络设置、互联互通、高级设置）；全屏时点顶部中间的小把手。关闭窗口会关机（先确认）。第一次只要在网络设置里粘贴订阅链接，分流会自动配好。虚拟机里用 `host:端口` 访问宿主机上的服务（仅 TCP，对应宿主的 localhost）。剪贴板（文字和图片，需要已登录的来宾 Agent）、扬声器和麦克风默认共享，可在高级设置里关闭；麦克风还需要宿主 macOS 和来宾应用授权。文件共享走 NFS：在「互联互通」里打开要共享的文件夹（默认桌面、文稿、下载；可以添加其他文件夹，但个人目录、资源库、整块硬盘这类含系统和软件数据的位置不能共享），主目录里的文件夹（桌面、文稿、下载等）在来宾里和宿主是同一个路径；其他位置的在来宾的 `/Users/Shared/<文件夹名>`。都是读写的。开关立即生效。来宾里的应用第一次访问时，macOS 会询问是否允许访问网络宗卷，需要点「允许」。未设置代理时，来宾有网卡和地址，但无法联网。

首次请求宿主麦克风授权时，也可以选择「暂不接入麦克风，先启动」。之后完成授权并重启虚拟机，麦克风才会接入。

推荐使用 sing-box JSON。配置保存在 `$P/singbox.json`，例如：

```json
{
  "outbounds": [
    {"type": "socks", "tag": "main", "server": "192.0.2.10", "server_port": 1080}
  ],
  "route": {"final": "main"},
  "dns": {
    "servers": [
      {"type": "tcp", "tag": "remote", "server": "1.1.1.1", "detour": "main"}
    ],
    "final": "remote"
  }
}
```

- avm 提供名为 `avm-guest` 的入口。配置可省略 `inbounds`，或者填空数组。虚拟网卡仍由 avm 网关接管。
- 可用 `route.rules` 分流 TCP 连接，用 `dns.rules` 分流 DNS。使用域名流量规则时，默认开启 DNS 反向映射，也可在路由规则中显式加 `sniff`。来宾的 UDP 走同一套规则，出口节点或链上任何一层带不动 UDP 时丢弃，不改走别的出口。
- 可配置代理协议、`detour` 串联、`selector` 和 `urltest`。在 `route.final` 指定默认代理才会放行未命中的连接。省略时默认使用 `avm-block`，代理故障也不会回退直连。
- DNS 上游必须为远端 IP，并设置 `detour`。省略 DNS 上游时，经默认出口访问 `1.1.1.1:53`。默认出口为阻断时，该路径也会阻断。
- 节点的 `server` 当前必须填 IP，TLS 的 `server_name` 仍可填域名。配置拒绝直连、宿主 DNS、宿主监听与 TUN、下载型规则集和其他未开放的顶层功能。
- `avm-gateway check /path/to/singbox.json` 可验证标准配置能否启动。标准配置允许有意阻断，因此通过校验不代表真实节点可达。


### 命令行

设置窗口里能做的事命令行都能做(`avm help`),包括手动添加订阅解析不了的节点,见[仓库首页](../README.md)。

### 整份配置的应用命令

发行版运行 `avm network proxy status`、`avm network proxy check <配置文件>` 和 `avm network proxy apply <配置文件>`;开发版在 `network` 前加 `-root <profile>`。`check` 检查配置是否可加载,不保证实际连通。`apply` 要求来宾 Agent 已运行,会确认网关加载并从来宾检查出口;失败时恢复并确认原配置,如遇其他进程并发修改则不覆盖其内容。配置与界面中的代理开关使用同一把锁。

### 兼容旧文件和旧格式

只有 `singbox.json` 不存在时才读取同目录的旧 `gateway.json`。配置界面保存时统一写入 `singbox.json`。

放在 `$P/singbox.json`。没有这个文件时,来宾有网卡和地址,但出不去。

```json
{
  "dns": "223.5.5.5:53",
  "active": "main",
  "chains": {
    "main":   [{"type": "socks", "server": "192.0.2.10", "server_port": 1080}],
    "backup": [{"type": "socks", "server": "192.0.2.20", "server_port": 1080},
               {"type": "shadowsocks", "server": "198.51.100.7", "server_port": 8388,
                "method": "aes-128-gcm", "password": "..."}]
  }
}
```

- `chains`:每条链是一组 sing-box 出站,按顺序串联。后一跳经前一跳拨号,最后一跳就是出口。
- `active`:当前使用的链。
- `dns`:来宾的 DNS 查询都经当前链,以 TCP 发到这个上游。
- 允许的类型:socks、http、shadowsocks、vmess、vless、anytls、trojan、hysteria2、tuic。
- `server` 和 `dns` 都必须写 IP 地址,不能写域名,这样不会用到宿主机的 DNS。
- 不能写 tag、detour、bind_interface、domain_resolver 这类会绕开链的字段,也不能有 direct、block、selector 出站。不合规的配置会被拒绝。

先检查一份配置:它会校验格式,并经链发一次 DNS 查询。

```sh
"$A/avm-gateway" check /path/to/singbox.json      # 打印 chain ok 表示可用
```

## 4. 一键启动

二选一:

- 命令行:`"$A/avm" -root "$P" start`。启动 VM 和网关,VM 关机后命令才返回。
- 图形界面:`open -n "$R/AVM-Go.app" --args -root "$P"`,然后点"打开桌面"。

两种方式走的是同一段代码。

## 5. 运行中切换代理(VM 不重启)

任选一种:

- 直接替换 `$P/singbox.json`。先写到临时文件再 `mv` 过去,网关会在约 0.5 秒内发现变化。
- 网络设置页:添加订阅或节点直接保存生效;分流图上的改动停手约 1 秒后自动保存生效,底部提示可以撤销,保存失败时图退回原来生效的线路。流程图右上角的「恢复默认」(已经是默认时不显示)按节点重新自动分配:AI 一行、中国大陆和本地网络一行直连、其它一行,常见网站收回目标库。

启动器导入会先运行 `avm-gateway check`。标准 sing-box 配置通过检查仅表示配置可加载,不代表链路连通。

切换规则:

- 旧格式链路在切换前进行 DNS 探测;标准 sing-box 策略只进行加载验证,实际可达性需要另行检查。
- 生效时,所有旧连接都会被重置,来宾里的应用会立刻重连,新连接走新链路。
- 旧格式探测或配置加载失败时保留旧链路,原因写在日志里。标准配置加载成功但链路不通时,必须自行恢复原配置。

## 6. 隔离规则(fail-closed)

- VM 只有一块网卡,接在网关上;没有 NAT,也没有桥接。
- 网关自己应答 DHCP,只给一个固定租约:来宾 10.77.0.2,网关和 DNS 都是 10.77.0.1。ARP 只应答网关地址。
- 转发 TCP、DNS 和 UDP。UDP 和 TCP 走同一套分流规则:所选节点(以及它前面串联的每一层)支持 UDP 才发得出去,否则丢弃。HTTP 节点不支持 UDP;Hysteria2、TUIC、Shadowsocks、Trojan、VMess、VLESS、SOCKS 支持,但服务器端也要开着。
- 网页的 QUIC(UDP 443)按其中的域名分流;读不出域名时丢弃,浏览器会改用 TCP。
- 没有域名的 UDP(WebRTC、打洞)默认和 AI 目的地同一线路(线路页里的「UDP」);把它拖出来单独成行,可以另选线路或阻断。
- ICMP 和 IPv6 一律丢弃。旧的 `chains` 配置格式只转发 TCP 和 DNS。
- 目的地是私有或共享地址的连接一律拒绝,避免来宾借出口节点进入你的内网:10/8、172.16/12、192.168/16、100.64/10、169.254/16、198.18/15,以及回环、组播、广播。
- 链路不通时不回 RST,也不回 ICMP。来宾看到的是连接超时,网卡一直保持连接。
- 网关崩溃后,由 VM 进程在同一块网卡上自动重启它,VM 不受影响。

## 7. 自己验证隔离

在来宾里(或用 `avm exec`):

- `curl https://myip.ipip.net`:应显示出口节点的 IP,不是宿主机的 IP。
- 访问宿主的局域网 IP、Tailscale IP、127.0.0.1 或 10.77.0.1 上的服务:都应失败。
- 停掉第一跳代理:`curl -m 10 http://1.1.1.1` 应超时(curl 退出码 28),而不是被拒绝;代理恢复后自动通。
- 下载过程中替换 `singbox.json`:下载连接应被重置(curl 56);之后的新连接出口变为新链路的 IP。

## 8. 日志与排查

VM 进程和网关的输出,在命令行启动时打印到终端,在图形界面启动时写进 `$P/launcher.log`。常见日志:

| 日志 | 含义 |
|---|---|
| `avm-gateway: switched to chain "x"` | 已切换到链 x |
| `avm-gateway: keeping current chain: ...` | 新配置未生效,继续用旧链路,后面是原因 |
| `avm-gateway: tcp <目的>: exit refused: ...` | 该连接没能经链建立,来宾只会看到超时 |
| `avm-vm-go: gateway pid N exited (...); restarting` | 网关退出并被重新拉起 |

## 9. 开发用功能(只在设置环境变量时启用)

- **`AVM_DEV_INPUT=1`**:VM 进程在 `$P/input.sock`(权限 0600)上接受 `key`、`click`、`shot`、`vnc`、`toolbar` 命令,把键盘和鼠标事件直接交给来宾视图。宿主机锁屏时也能用来自动走完设置向导。`scripts/dev-vm.sh` 打开的 dev 版默认开启。`shot <png 路径>` 截下虚拟机窗口;`click <x> <y>` 的坐标是来宾画面内的点,左上角为原点(Retina 截图上的像素坐标除以 2,纵向再减去 32 点的标题栏)。来宾显示器休眠时截图是黑的,先发一次 `key 56` 唤醒。
- **`AVM_DEV_VNC=<密码>`**:开启 Virtualization 内置的 VNC 服务,用于在没有屏幕录制权限时(比如通过 ssh)读取来宾画面。
  - 它监听所有网卡,所以必须设置至少 8 位的密码,而且只应在设置阶段短时开启。
  - 查端口:向 `input.sock` 发 `vnc` 命令。

正常启动正式版时这两项都不开启。


在网络设置页点节点列表标题旁的「＋」粘贴订阅链接或节点链接;增删节点和订阅直接生效。子电脑在左上角，下面一行一个分组：「访问」框里是这一行的目的地（Claude、ChatGPT、Gemini、UDP、中国大陆、本地网络），右边从左到右是依次串联的节点框，把节点拖进框里，拖到「+」框增加一级。把目的地芯片拖出来放到行与行之间就单独成行，拖到别的行的「访问」框里就并进那一行，按住「访问」框里的空白处可以拖着整行换位置；最下面的「访问 其它」固定，管所有没匹配到的流量。左下角的目标库里有 Google、YouTube、Apple 等常见网站，拖到图上单独成行或并进某一行；把标签拖回目标库就拿掉，它的流量重新跟「其它」走。同一框里的节点互为备份并自动择优；想固定出口，最后一框只放一个节点。空规则默认阻断，「宿主直连」只能单独使用。改动自动保存生效；每条线路右侧的末端框显示通不通和一个耗时（几个测试网站时取最慢的；还没测时显示「未测」，全部失败显示「不通」，部分失败显示如「3/4 通」），点一下展开每个网站的结果并重新测速。本地网络直连时测的是宿主的路由器，展开后能看到它的地址。AI 服务规则覆盖 Claude、OpenAI、Gemini 等。
