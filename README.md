# AVM

在你的 Mac 里再开一台 Mac(下面叫「子电脑」),它上网只走你选的线路:节点断了就断网,不会改走本机网络。

**用法:把这个仓库的链接交给你的 AI,告诉它你要什么。** 比如「帮我装上 AVM,订阅链接是 …,AI 网站走美国节点」。安装、创建、启动和配置全部可以用命令行完成,下面是写给 AI 的说明。

AVM 不提供代理节点,需要你自己有订阅或节点。

## 给 AI:先看这些

- 要求:Apple 芯片的 Mac,约 100 GB 空闲磁盘。
- 订阅链接和节点配置里有密码。只在完成任务需要时读取,不要写进聊天、日志或版本库。
- 不要为了让网络通而修改这台 Mac 的网络设置、防火墙或 VPN,也不要让子电脑直连,除非用户明确要求。断网是设计如此。
- `avm link guestControl on` 让子电脑里的程序完全控制这台 Mac,`avm advanced delete --yes` 删掉子电脑里的全部内容。两者都只在用户明确要求时做。
- macOS 弹出的权限框(麦克风、文件夹访问等)请用户自己点。

## 安装、创建、启动

```sh
curl -fL -o /tmp/AVM.zip https://github.com/wangzexi/avm/releases/latest/download/AVM.zip
ditto -x -k /tmp/AVM.zip /Applications
avm=/Applications/AVM.app/Contents/MacOS/avm

$avm create                  # 从苹果下载 macOS 并安装,要很久;打印进度,装好才返回
open /Applications/AVM.app   # 启动子电脑;第一次开机会自己建好账户
until $avm vm true 2>/dev/null; do sleep 10; done   # 等它能执行命令
$avm status                  # 现状(JSON)
```

下文把 `$avm` 写作 `avm`。`avm help` 列出全部命令,以它为准。

- 账户由 AVM 生成,用 `avm advanced login` 查看用户名和密码。
- 关机 `avm stop`;再开 `open /Applications/AVM.app`。
- 装新版本 `avm advanced update`;应用不会自己更新。

## 配置网络

有四条规则,各走各的线路:`ai`、`cn`(中国大陆)、`lan`(本地网络)、`other`(其他)。没有节点的规则会阻断。

添加订阅。第一次添加会自动分好线路并生效:

```sh
avm network sub add "https://..."
avm network node list
```

改线路。每个参数是一跳,多个参数按顺序串联;同一跳里用逗号分开的节点自动挑快的;直连写 `direct`:

```sh
avm network route set ai "节点A,节点B"    # A、B 里挑快的
avm network route set other 节点A 节点C   # 先经过 A,再经过 C
```

改完实测。改动立即生效,子电脑不用重启:

```sh
avm network route test ai            # sites_ms 里 -1 表示不通
avm network route trace youtube.com  # 这个网站实际走哪条规则、哪个节点
```

订阅里解析不了的节点,写成一个 [sing-box 出站](https://sing-box.sagernet.org/configuration/outbound/)对象手动添加(订阅更新不会覆盖它):

```sh
echo '{"type":"hysteria2","server":"example.com","server_port":443,"password":"...","tls":{"enabled":true}}' | avm network node add "我的节点" -
```

- 只写一个节点对象,不要写 `tag` 和 `detour`,串联用 `route set` 表达。
- `server` 可以写域名;不要关闭证书校验。
- 网关不接受的字段会直接报错,原有配置不变。

规则不够用时,可以直接给一份完整的 sing-box 配置:`avm network proxy check <文件>` 检查,`avm network proxy apply <文件>` 应用(子电脑要开着,出口验证失败会恢复原配置)。它会取代上面的规则;配置里不能有 direct 出站、监听端口、TUN 或远程规则集。

## 在子电脑里干活

子电脑开着并已登录时:

```sh
avm vm "sw_vers"                        # 用 zsh 执行一行
avm vm open -a Safari https://example.com
avm exec -- /usr/bin/uptime             # 不经过 shell
```

用法和 ssh 一样:输出实时返回,管道输入会传进去。装软件、改设置、传文件都走它。

如果你(AI)运行在子电脑里面,反过来用 `avm host "命令"` 操作外面的 Mac、`avm screen` 看和点它的屏幕。这需要用户先打开「子电脑操作这台电脑」,`avm help` 有说明。

## 共享和其他设置

和设置窗口一一对应:

```sh
avm link folder add ~/workspace    # 共享文件夹,子电脑里是同样的路径
avm link folder list
avm advanced clipboard off         # 剪贴板、audio、microphone
avm advanced cpus 8                # 还有 memory(GB),下次启动生效
```

订阅每天自动更新;也可以 `avm network sub update`。

---

## 开发

```sh
zsh -lc scripts/check.sh        # 全部检查
zsh -lc scripts/build-go-vm.sh  # 构建开发版
```

[开发版使用说明](docs/usage.md) · [测试](docs/testing.md) · [发布新版本](docs/release.md) · [产品说明](docs/product.md) · [设计记录](docs/design/)

开发版的命令在 `~/.avm-dev/AVM-Dev.app`。

[GPL-3.0](LICENSE)。网络部分内嵌 [sing-box](https://github.com/SagerNet/sing-box);全部依赖见[第三方依赖](docs/third-party.md)。
