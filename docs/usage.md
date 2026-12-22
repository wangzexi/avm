# 使用 AVM

AVM 在 Apple 芯片的 Mac 上运行一台 macOS 子电脑。你可以在「网络设置」让不同目的地走不同线路。代理线路失败时，受影响的流量停止。直连、本地网络、`host` 与 Tailscale 各有明确的[适用范围](design/egress-policy.md)。

## 创建和打开

1. 打开 AVM，在创建页确认用户名、输入至少四位的密码，再开始安装。需要下载安装包时在数据卷预留 50 GB，已有安装包时预留 30 GB。图形安装使用「下载」目录中的 Apple 安装包。下载或安装中断后，按创建页提示重新输入密码再试。
2. 首次启动自动创建账号、安装 Agent 并设置自动登录、远程登录和屏幕共享。第一次登录后会自动重启一次，尝试完成屏幕共享和共享目录权限的设置。
3. 之后打开 AVM 即进入桌面。点标题栏的设置按钮，全屏时点顶部中间的小把手。关闭桌面窗口会先确认关机。处理器、内存、硬盘和删除入口在「高级设置」。硬盘下次启动时扩容，至少增加 8 GiB，扩容后不能缩回。删除会移除这台子电脑的数据，网络与共享设置仍保存在 AVM 的数据目录。

## 配置线路

1. 在「网络设置」添加订阅。第一次添加后会探测节点的可达性和出口地区，再自动分配线路。中国大陆和本地网络默认直连。需要经节点访问时，可拖入自己的节点。清空某行会阻断命中该行的流量。
2. 点节点列表旁的「＋」可继续添加订阅或单个节点。把节点拖进同一框会加入候选，把它拖到前后不同的框会串联。需要固定最后一跳时，最后一个框只放一个节点。直连必须单独用。订阅可手动刷新，子电脑运行时也会定期刷新。
3. 同一行的目的地共用线路。把标签拖到行间可分行，拖进另一行可合并，也可以从「目标」栏拖入 Google、YouTube 等目的地，或把不用的标签拖回「目标」栏。最下方「其他」负责未匹配的流量。「UDP」接收未被网站规则认领的 UDP，默认跟 Claude 等同一行。可把它分行、改线路或清空阻断。
4. 修改停手后自动保存，提示里可撤销一步。点线路末端的网站名，或在「试一下」里输入网址，可看它走哪条线路、通不通和耗时。一个 HTTP 响应表明连通，账号能否使用取决于服务本身。

普通 UDP 与 TCP 一起分流，线路中任一跳所选的节点不支持 UDP 时丢弃。浏览器的 QUIC 可按握手域名分流，无法识别时丢弃。浏览器可以自行回退 TCP。代理故障时检查对应规则和节点，所选线路故障时不会改走直连。「恢复默认」会用可达节点重新分配，可从保存提示撤销。

### 让 AI 帮您加目的地

可以把下面这段话直接发给主电脑上的 AI，并换成自己的名称和匹配条件。

> 请用主电脑上的 `avm network destination add` 添加名为「公司内网」的目的地。匹配 `corp.example.com` 及其子域、精确匹配 `git.example.org`，并匹配 IP 段 `10.20.0.0/16`。用 `avm network destination list --json` 核对后告诉我 ID，先留在「目标」栏。

也可以在主电脑的终端运行。

```sh
avm network destination add 公司内网 --suffix corp.example.com --domain git.example.org --cidr 10.20.0.0/16 --json
avm network destination list --json
avm network destination remove 公司内网 --json
```

每种匹配参数都可以重复。添加后重新打开「网络设置」，从「目标」栏把标签拖进已有行来共用线路，或拖到行间再为它选线路。空线路会阻断该行匹配的流量。与已启用「本地网络」重叠的 IP 段应放在同一行。也可请 AI 用 `avm network route set <目的地ID> <节点>` 为目的地设置线路，设置前先通过 `avm network route list` 确认它是否已和其他目的地同行。删除可用名称或 ID，命令会提示被移除的线路配置。

## 共享和互相操作

- 在「互联互通」勾选读写共享文件夹，默认桌面、文稿、下载。主目录里的文件夹优先挂在子电脑的同一相对位置，其他文件夹挂到 `/Users/Shared`。如果原位置有文件，AVM 会尝试使用 `/Users/Shared` 下的空位置。应用第一次访问可能需要允许访问网络宗卷。主目录、资源库、AVM 数据目录及包含这些目录的位置不可共享。
- 剪贴板、扬声器和麦克风默认开启。已登录且 Agent 可用时可同步剪贴板文字、图片和文件。声音和麦克风改动下次启动生效，麦克风还需要主电脑的 macOS 授权和子电脑应用授权。
- 「主电脑控制子电脑」中的「SSH」默认开启。要使用系统的 `ssh`、`scp` 或 `rsync`，请在「SSH 配置」子行点「添加 SSH 配置」并确认。也可直接用 `avm vm "命令"` 或 `avm exec -- /usr/bin/sw_vers`。子电脑须已开机并登录。「查看和操作屏幕」默认关闭，打开后可截图和发送键鼠输入。
- 「子电脑控制主电脑」中的「运行命令」和「查看和操作屏幕」默认为关闭。开启「运行命令」后，可在子电脑用 `avm host "命令"` 以主电脑用户身份执行命令。开启「查看和操作屏幕」后，通过「屏幕录制」和「辅助功能」子行分别授权截图和键鼠输入。每项开启后都可以点「复制说明」，把对应的用法粘贴给 AI。
- 在子电脑里，通过 `host` 可以访问主电脑回环上的 TCP 服务。它不依赖代理节点。使用文件共享和主电脑控制时也会用到这个地址。[出口类型与例外](design/egress-policy.md)

### 两个方向的屏幕操作

| 在哪里运行 | 操作哪台电脑 | 命令 | 如何开启 |
| --- | --- | --- | --- |
| 主电脑 | 子电脑 | `avm screen list`、`avm screen shot [文件]`、`avm screen click X Y` | 在「主电脑控制子电脑」开启「查看和操作屏幕」（默认关）。截图时子电脑须正在运行，窗口位于当前空间且未最小化。 |
| 子电脑 | 主电脑 | `avm host screen list`、`avm host screen shot [文件]`、`avm host screen click X Y` | 在「子电脑控制主电脑」开启「查看和操作屏幕」，并在主电脑分别授予「屏幕录制」和「辅助功能」权限。 |

两边也支持 `double`、`right`、`move`、`drag`、`scroll`、`type` 和 `key`。主电脑用 `avm screen help` 查看完整用法。`avm screen shot` 只截 AVM 窗口里的子电脑画面，默认保存到 `/tmp/avm-screen-*.png` 的私有临时文件并打印路径。`list` 显示 PNG 的像素尺寸。先截图，再从 PNG 左上角按像素确定坐标。如果窗口大小或显示器缩放改变了截图尺寸，请重新截图。主电脑向子电脑打字使用美式键盘布局，可输入 ASCII。子电脑通过 `avm host screen -d N` 选择主电脑的显示器。[屏幕设计](design/remote-access.md#主电脑查看和操作屏幕)

## 远程访问

加入 Tailscale 后，「互联互通 → 外部设备连入」下会显示「连接方式」：SSH（端口 22）和远程桌面（端口 5900）。没有加入 Tailscale 时这一块不显示。外部设备只能通过 Tailscale 网络连入。请在「互联互通」启用 Tailscale，在主电脑浏览器登录，并在需要时等待管理员批准此设备。Tailscale 未连接时，外部设备无法连入。

Tailscale 连接后，设置页显示节点名和地址。获准的设备可用 SSH 或远程桌面（屏幕共享）客户端连接，用子电脑的用户名和创建时设定的密码登录。若子电脑的对应服务未开启，可在子电脑的「系统设置 → 通用 → 共享」里开启。AVM 的账号记录不保存可供查看的密码，修改密码请用子电脑的系统设置。

要让获准的另一台设备使用相同线路，在设置里打开「允许其他设备从这里上网」，在 Tailscale 后台批准，再从客户端选用该出口。子电脑须开机，主电脑保持唤醒。Tailscale 出口支持 IPv4 TCP 和 DNS，语音和视频等依赖的非 DNS UDP 无法经这个出口转发。[Tailscale 接入](design/tailnet-integration.md)

在「互联互通 → 主电脑控制子电脑」打开「SSH」并确认添加 SSH 配置。开关已经打开时，可通过「SSH 配置」子行添加。配置完成后，主电脑可用 `ssh avm` 免密码连接，默认开发版用 `ssh avm-dev`，其他 profile 的别名可从「复制说明」获取。例如 `ssh -L 8080:127.0.0.1:80 avm` 或 `scp avm:~/example.txt .`。也可以直接运行 `avm ssh`，例如 `avm ssh -t -- top`。AVM 提供 SSH 签名，并在子电脑离线安装时准备公钥。需要手动配置时，`avm ssh-config` 输出可粘贴到主电脑 SSH 配置顶部的 Include 行。[主电脑 SSH 设计](design/remote-access.md#从主电脑连接-ssh)

## 命令行

发行版可把 `/Applications/avm.app/Contents/MacOS` 加进 PATH。用 `avm help` 查看命令。以下示例不包含订阅或节点凭据。

```sh
avm status
avm network route list
avm network route trace https://example.com
avm exec -- /usr/bin/sw_vers
```

`trace` 实际访问一次地址，报告命中的规则和所选线路。 `avm network node add <名字> <文件|->` 可从单个 sing-box 出站 JSON 添加节点。节点详细配置和订阅链接可能含凭据，应保存在私有目录，避免放进版本库和日志。用 `avm stop` 请求正常关机。用 `avm advanced delete --yes` 删除前须关机。

整份标准配置可用 `avm network proxy check <文件>` 校验能否加载。`avm network proxy apply <文件>` 会确认网关加载，再在子电脑里实测，要求 Agent 可用。失败时尝试恢复并确认旧配置。界面和 CLI 共用配置锁。标准配置通过 `check` 也可能只包含阻断规则。[配置格式与兼容](design/go-gateway.md#配置格式) · [热加载](design/go-gateway.md#应用切换与观察)

## 开发版

使用独立应用和私有 profile，避免覆盖运行中的应用或磁盘。下例的目录需使用新的名称。首次创建时需要下载 IPSW，遵守仓库对大文件与空闲空间的约束。开发测试可使用你已准备好的本地 IPSW 或关机模板。

```sh
R="$HOME/.avm-dev"
A="$R/AVM-Local.app/Contents/MacOS"
P="$R/profile-local"
scripts/build-go-vm.sh "$R/AVM-Local.app"
"$A/avm" -root "$P" help
```

- 主要程序为 `avm`、`avm-vm-go`、`avm-network` 和 `avm-gateway`。Agent 与手动安装脚本位于包内 `Contents/Resources/bootstrap`。
- 终端安装用 `"$A/avm" -root "$P" create`，它从终端或标准输入取得密码。已有 IPSW 时，可先创建权限 0700 的 profile，再用 `"$A/avm-vm-go" -root "$P" -install /path/to/local.ipsw`，经标准输入传入一行密码。不要在命令参数或历史里写密码。
- `"$A/avm" -root "$P" start` 从终端启动，或用 `open -n "$R/AVM-Local.app" --args -root "$P"` 打开应用。安装好的 profile 直接进入桌面。图形启动的进程输出记录在 `$P/launcher.log`，终端启动时可看终端输出。用 `"$A/avm" -root "$P" network proxy status` 确认实际生效的配置。
- 准备好的关机模板可用底层命令 `"$A/avm-vm-go" -root "$P" -clone-from "$R/<模板profile>"` 克隆。目标目录要预先建好，和模板位于同一 APFS 卷。模板准备及个性化见[安装设计](design/first-launch.md#模板克隆)。为旧子电脑补装 Agent 见[命令通道](design/host-exec.md#主电脑操作子电脑avm-vm)。
- 隔离、远程访问和 UDP 的实机步骤见[人工验收清单](testing.md)。验收上网阻断时，应先清空测试目的地命中的线路，或让其代理失效，同时核对是否另有显式直连、LAN 与 `host` 通道。
