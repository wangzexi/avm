# AVM

在你的 Mac 里再开一台 Mac，它上网只走你选的线路。

- **一键创建**：自动下载 macOS、安装、建好账户，不用填任何东西。
- **网络隔离**：子电脑的流量只能从你配置的节点出去；节点断了就断网，不会改走本机网络。
- **按用途分流**：AI、中国大陆、本地网络、其他各走各的线路，支持几选一和多跳串联，在一张图上拖拽完成。
- **两台电脑互通**：共享文件夹（子电脑里是同样的路径）、剪贴板、声音；可以让一边的 AI 操作另一边。
- **能让 AI 来配置**：界面上能做的事命令行都能做，应用解析不了的节点也能手动加，见[让 AI 帮你配置](docs/ai-configuration.md)。
- **一键更新**：在设置里点「检查更新」即可装好新版，子电脑不用重启。

需要 Apple 芯片的 Mac 和约 100 GB 空闲磁盘。

## 安装

1. 从本仓库的 Releases 页面下载 `AVM.zip`，解压后把 `AVM.app` 放进「应用程序」。
2. 第一次打开时 macOS 会拦一下（应用没有苹果的付费签名）：到「系统设置 → 隐私与安全性」点「仍要打开」。
3. 点「开始创建」，装好后粘贴你的订阅链接。

AVM 不提供代理节点。

## 开发

```sh
zsh -lc scripts/check.sh        # 全部检查
zsh -lc scripts/build-go-vm.sh  # 构建开发版
```

- [使用说明](docs/usage.md)
- [测试](docs/testing.md)
- [发布新版本](docs/release.md)
- [产品说明](docs/product.md) 和[设计记录](docs/design/)

## 许可证

[GPL-3.0](LICENSE)。网络部分内嵌 [sing-box](https://github.com/SagerNet/sing-box)；全部依赖见[第三方依赖](docs/third-party.md)。
