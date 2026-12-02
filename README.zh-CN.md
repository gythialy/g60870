# g60870

<img src="docs/assets/banner.svg" alt="g60870 — IEC 60870-5-101/-104 in Go" width="100%">

[English](README.md) | **简体中文**

[![CI](https://github.com/gythialy/g60870/actions/workflows/ci.yaml/badge.svg)](https://github.com/gythialy/g60870/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/gythialy/g60870.svg)](https://pkg.go.dev/github.com/gythialy/g60870)
[![Go Version](https://img.shields.io/badge/go-1.26-blue.svg)](https://go.dev/)
[![Coverage](https://img.shields.io/badge/coverage-90%25-brightgreen.svg)](#)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

> **⚠️ 实验性项目，仍在开发中。**
> 尚无可用版本。API 会随时变化，请不要把本库接入生产 SCADA 系统。
>
> **状态：** 预发布，最新标签 v0.2.1 —— 已包含什么、改了什么、还缺什么，见
> [CHANGELOG.md](CHANGELOG.md)。

纯 Go 实现的 IEC 60870-5-101 与 IEC 60870-5-104 远动协议，同时支持控制站（主站）
和被控站（从站）。

实现遵循标准与国内电网规范（DL/T 634.5101-2002、DL/T 634.5104-2002 及南网实施
细则），两种协议共享同一应用层。

## 特性

**IEC 60870-5-104**
- I/S/U 帧、15 位序号、k/w 窗口
- t1/t2/t3 定时器、STARTDT/STOPDT/TESTFR
- 可配置的严格/宽松序号缺口与未知类型处理
- TLS，支持客户端证书认证

**IEC 60870-5-101**
- FT1.2 帧：单字符、固定帧、可变帧、MOD 256 校验
- 平衡与非平衡传输，按配置选择
- FCB/FCV 重复检测与重传、class 1 / class 2 数据、ACD/DFC
- 单线路多点轮询，每个站地址一个逻辑链路
- 任意 `io.ReadWriter` 可作线路，另带伪终端模拟器
  （`transport/serial.Sim`），无硬件也能跑 101；串口驱动和 TCP 串口网关尚未实现

**应用层**
- Type ID 1–127，私有/扩展类型 128–255，提供注册钩子
- CP16Time2a、CP24Time2a、CP56Time2a 时标
- 区域规范可配置的 COT/CA/IOA 字段长度

**站层**
- 点表，支持总召组归属与变化通知
- 站总召与组总召，SQ=1 打包
- 变化检测与 SOE 上送，带加权优先队列
- 遥控：选择 / 执行 / 终止，带超时与否定确认
- 对时，支持接受或仅记录策略

**运行能力**
- 双网冗余：双平面、单活、无数据探测、切换后重新总召
- 非阻塞抓包：有界环形缓冲、滚动记录文件、回放
- 104 会话结构化日志（`log/slog`）、帧跟踪与计数
- IEC 与国内电网预设，所有参数均可覆盖

## 安装

```bash
go get github.com/gythialy/g60870
```

尚未发布可用版本 —— 上面的导入路径是目标路径。

## 使用

下面的代码展示目标 API 形态。**IEC 104 主站**：

```go
conn, err := apci.Dial(ctx, "192.0.2.10:2404", apci.Options{Profile: profile.DL5104})
if err != nil {
    return err
}
defer conn.Close()

m := station.NewMaster(conn, station.Options{Profile: profile.DL5104})
m.OnASDU(func(a *iec.ASDU) { log.Printf("%s CA=%d objects=%d", a.Type, a.CA, len(a.Objects)) })

// 依次执行 STARTDT、站总召、对时。
if err := m.Start(ctx); err != nil {
    return err
}

// 先选择，再执行。
if err := m.Select(ctx, 1, 0x6001, iec.SingleCommand{On: true}); err != nil {
    return err
}
return m.Execute(ctx, 1, 0x6001, iec.SingleCommand{On: true})
```

**IEC 101 从站**：

```go
bus, err := ft12.Open("/dev/ttyUSB0", ft12.Options{
    Baud: 9600, Parity: ft12.Even, Mode: profile.Unbalanced,
})
if err != nil {
    return err
}

o := station.NewOutstation(bus.Addr(1), station.Options{Profile: profile.DL5101})
o.SetPoint(0x0001, iec.SinglePoint{Val: true})   // 触发 COT 3 变化
return o.Run(ctx)
```

**无硬件运行**：

```go
// 伪终端对模拟串口，链路复位、轮询、帧间隔时序都能在测试和示例中验证。
pair := serial.Sim()
primary := ft12.New(pair.A, ft12.Options{Baud: 9600, Mode: profile.Unbalanced})
secondary := ft12.New(pair.B, ft12.Options{Baud: 9600, Mode: profile.Unbalanced})
```

**帧抓包**：

```go
rec, err := capture.New(capture.Options{
    Path:     "/var/log/g60870",
    MaxSize:  100 << 20,
    Rotate:   time.Hour,
    Capacity: 8192,
})
if err != nil {
    return err
}
defer rec.Close()

conn, err := apci.Dial(ctx, addr, apci.Options{Profile: profile.DL5104, Recorder: rec})
```

抓包在独立 goroutine 中运行于有界环形缓冲之后：磁盘慢时丢记录并累加计数，绝不拖慢
链路。

## 演示

本地跑完整门禁（构建、vet、测试、竞态检测、覆盖率门禁、lint、基准门禁、模糊测试）：

```bash
make all && make test-race && make cover-gate && make lint && make bench-gate && FUZZTIME=10s make fuzz && make examples
```

用伪终端模拟器跑一次抓包/回放（无需硬件）：

```bash
go test ./ft12/... -run TestBus -v
```

## 文档

- [架构](docs/design/architecture.md) — 分层、设计决策、并发模型、协议细节、测试方法、
  性能预算。
- [SDK 使用](docs/sdk-usage.zh-CN.md) — 主站、从站、扩展点、字段长度。
- [开发指南](docs/development.zh-CN.md) — 构建、测试、覆盖率下限、基准。
- [扩展报文帧](docs/design/extension-frames.md) — 私有类型、codec、SDK 钩子。

## 许可证

MIT，见 [LICENSE](LICENSE)。
