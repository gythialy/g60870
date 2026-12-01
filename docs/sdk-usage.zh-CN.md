# SDK 使用（g60870）

[English](sdk-usage.md) | **简体中文**

`sdk` 包是 Tier 1：把底层包组合成可直接使用的主站和从站。它不新增行为；每个选项
都能回退到底层包。

## IEC 104 主站

```go
m, err := sdk.NewMaster(ctx, "192.0.2.10:2404", sdk.MasterOptions{
    Profile: profile.DL5104,
    CA:      1,
    OnASDU:  func(a *iec.ASDU) { log.Printf("%s CA=%d", a.Type, a.CA) },
})
if err != nil { return err }
defer m.Stop(ctx)
if err := m.Start(ctx); err != nil { return err }
```

## 被控站（从站）

```go
o, err := sdk.NewOutstation(conn, sdk.OutstationOptions{
    Profile: profile.DL5104,
    CA:      1,
    Points:  []station.Point{{IOA: 1, Kind: station.KindSingle, Group: 1}},
})
if err != nil { return err }
defer o.Stop(ctx)
go func() { _ = o.Run(ctx) }()
```

## 扩展点

- `MasterOptions.Conn` / `Dialer`：自带链路或拨号函数。
- `MasterOptions.Redundancy`：通过 `redundancy.Wrap` 做双平面冗余。
- `MasterOptions.Supervisor`：重连守护。
- `MasterOptions.Clock` / `Logger` / `Recorder`：注入时钟、日志、抓包。
- 需要完全控制时直接使用 Tier 2（`station.NewMaster`）。

## 字段长度

```go
// 使用 profile 默认值
opts.Profile = profile.DL5101
// 或显式覆盖
opts.Fields = iec.FieldLengths{COT: 1, CA: 2, IOA: 2}
```

零值从 profile 解析；非法值在构造时直接报错。
