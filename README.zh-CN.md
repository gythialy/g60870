<p align="center"><img src=".github/assets/banner.png" alt="g60870 —— 一个 Go 库，写尽 IEC 60870-5-101 与 -104" width="100%"></p>

[English](README.md) | **简体中文**

一个 Go 模块，同时实现 IEC 60870-5-101 与 -104：主站与被控站共用一套应用层，两个协议只在链路上分道。

[![CI](https://github.com/gythialy/g60870/actions/workflows/ci.yaml/badge.svg)](https://github.com/gythialy/g60870/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/gythialy/g60870.svg)](https://pkg.go.dev/github.com/gythialy/g60870)
[![Release](https://img.shields.io/github/v/tag/gythialy/g60870?label=release)](https://github.com/gythialy/g60870/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

> **pre-1.0。** 次版本之间 API 会变，目前还不适合驱动生产 SCADA 系统。
> 最新标签是 [v0.2.1](https://github.com/gythialy/g60870/releases/tag/v0.2.1)，改动见 [CHANGELOG.md](CHANGELOG.md)。

## 能力

- **跑主站** —— STARTDT、站总召、对时、选择/执行/终止、参数读写、文件传输。
- **跑被控站** —— 点表、分组总召、SOE 优先队列、远动状态机、对时策略、文件提供者。
- **顶得住** —— 双平面单活，冷备或热备，按探测切换并在切换后重总召。
- **看得见线路** —— 非阻塞抓包写入有界环形缓冲，滚动记录，用同一套解码器回放。
- **和别人的栈互通** —— 解码收两种系统地址写法；编码默认 lib60870 形态，对接 go-iecp5 打开 `EncodeOptions{SystemIOA: true}`。
- **数字靠得住** —— 已提交的内存分配基线、覆盖率下限，CI 跑带竞态检测的全套测试。

## 安装

```bash
go get github.com/gythialy/g60870
```

```go
m, err := sdk.NewMaster(ctx, "192.0.2.10:2404", sdk.MasterOptions{
    Profile: profile.DL5104,
    CA:      1,
})
if err != nil {
    return err
}
return m.Start(ctx) // STARTDT、总召、对时
```

## 文档

文档站中英双语：**https://gythialy.github.io/g60870/**

| | |
| --- | --- |
| [SDK 指南](https://gythialy.github.io/g60870/zh-CN/sdk-usage/) | 主站、从站、点表、命令、文件、逃生通道 |
| [架构](https://gythialy.github.io/g60870/zh-CN/design/architecture/) | 分层、状态机、错误模型、并发 |
| [互操作性](https://gythialy.github.io/g60870/zh-CN/design/interop-testing/) | lib60870 与 go-iecp5 的期望，以及它们之间的分歧 |
| [性能](https://gythialy.github.io/g60870/zh-CN/design/performance-baseline/) | 每帧分配、基线、门禁 |
| [功能拆解](https://gythialy.github.io/g60870/zh-CN/product/feature-breakdown/) | 每一项能力、对应 issue 与验收标准 |
| [开发](https://gythialy.github.io/g60870/zh-CN/development/) | 构建、测试、lint，提交前的门禁 |

API 文档：[pkg.go.dev/github.com/gythialy/g60870](https://pkg.go.dev/github.com/gythialy/g60870)。

## 许可

MIT，见 [LICENSE](LICENSE)。
