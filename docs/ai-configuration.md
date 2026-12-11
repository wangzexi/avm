# 让 AI 帮你配置 AVM

设置窗口里能做的事,命令行都能做。把下面这些交给运行在这台 Mac 上的 AI 即可。

## 约定(给 AI)

- 命令是 `/Applications/AVM.app/Contents/MacOS/avm`。先运行 `avm help` 看全部用法,`avm status` 看现状。开发版要在命令前加 `-root <profile>`。
- 订阅链接和节点配置里有密码:只在用户要求时读取(`avm network node show`),不要写进聊天、日志或版本库。
- AVM 不提供代理节点。不要为了让网络通而修改这台 Mac 的网络设置、防火墙或 Tailscale,也不要让子电脑直连,除非用户明确要求。
- `avm link guestControl on` 会让子电脑里的程序完全控制这台 Mac,只在用户明确要求时打开。

## 命令分组

和设置窗口的三页一一对应:`avm network`(网络设置:订阅 `sub`、节点 `node`、线路 `route`)、`avm link`(电脑互通:共享文件夹、两台电脑互相操作)、`avm advanced`(高级设置:剪贴板、声音、性能、更新、删除)。

## 常见任务

添加订阅(第一次会自动分好线路):

```sh
avm network sub add "https://..."
```

应用解析不了的节点:自己把它写成一个 [sing-box 出站](https://sing-box.sagernet.org/configuration/outbound/)对象,再手动添加。手动加的节点不会被订阅更新覆盖。

```sh
echo '{"type":"hysteria2","server":"example.com","server_port":443,"password":"...","tls":{"enabled":true}}' | avm network node add "我的节点" -
```

- 只写一个节点对象,不要写 `tag` 和 `detour`(串联用 `avm network route set` 表达)。
- `server` 写域名也可以,会解析成 IP;不要关闭证书校验。
- 网关不接受的字段会直接报错,原有配置不变。

让某类流量走它,然后实际测一下:

```sh
avm network route set ai "我的节点"
avm network route test ai
```

`ms` 为 -1 表示这条线路不通。改动立即生效,子电脑不用重启。

想知道某个网站实际走哪条规则、哪个节点:

```sh
avm network route trace youtube.com
```

## 整份 sing-box 配置

规则不够用时,可以绕开上面的规则模型,直接给网关一份 sing-box 配置:`avm network proxy check <文件>` 检查,`avm network proxy apply <文件>` 应用。`apply` 需要子电脑开着,会从子电脑里验证出口,失败就恢复原配置。注意它会取代设置窗口里的线路;配置里不能有 direct 出站、监听端口、TUN 或远程规则集。
