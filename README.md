# avm

avm 是运行在 macOS 上的一台 Mac「子电脑」，默认只通过你配置的代理上网，代理不可用时会阻断流量。

## 安装、创建和启动

需要 Apple 芯片的 Mac、约 50 GB 空闲磁盘，以及自己的代理订阅或节点。

```sh
curl -fL -o /tmp/avm.zip https://github.com/wangzexi/avm/releases/latest/download/avm.zip
ditto -x -k /tmp/avm.zip /Applications
export PATH="/Applications/avm.app/Contents/MacOS:$PATH"

avm create                  # 从 Apple 下载并安装 macOS，完成后返回
open /Applications/avm.app
until avm vm true 2>/dev/null; do sleep 10; done
```

首次启动会自动创建账户。macOS 弹出的麦克风、文件夹访问等权限框需由你亲自确认。

## 配置网络

四条规则分别是 `ai`（AI 服务）、`cn`（中国大陆）、`lan`（局域网）和 `other`（其他）。首次添加订阅会自动分配线路并生效，未配置出口的规则会阻断流量。

```sh
avm network sub add "https://..."
avm network node list
avm network route set ai "节点A,节点B"    # 在 A、B 中选快的
avm network route set other 节点A 节点C   # 按顺序串联
avm network route test ai
avm network route trace youtube.com
```

线路改动立即生效。订阅链接和节点配置含密码，请勿贴到聊天、日志或版本库。

在「Tailscale」设置页启用并登录，其他设备即可用 Tailscale IP 访问子电脑的端口。
允许其他设备从这里上网时，需在后台批准出口节点，流量按子电脑线路分流。
CLI 对应 `avm tailnet on`、`avm tailnet login-url` 和 `avm tailnet status`。

## 宿主端常用命令

```sh
avm status
avm vm "sw_vers"                    # 在子电脑里运行 Shell 命令
avm exec -- /usr/bin/uptime         # 在子电脑里直接执行程序
avm link folder list
avm advanced disk <GB>             # 扩大硬盘，下次启动子电脑生效
avm advanced login                  # 查看子电脑的用户名和密码
avm advanced update                 # 安装新版本
avm stop
avm help
```

执行以下命令前请确认后果。

- `avm link guestControl on` 允许子电脑里的程序完全控制宿主 Mac。
- `avm advanced delete --yes` 会删除子电脑及其中的所有数据。

## 文档

[使用说明](docs/usage.md) · [产品说明](docs/product.md) · [设计记录](docs/design/) · [测试](docs/testing.md) · [发布流程](docs/release.md) · [第三方依赖](docs/third-party.md)

许可证为 [GPL-3.0](LICENSE)。
