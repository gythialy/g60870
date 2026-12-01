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

## 扩展报文帧

私有/厂商 ASDU 类型（128–255）走同一条链路和同一套头。构造主站或从站前先注册
codec：

```go
// 不透明：逐字节保留载荷
if err := sdk.RegisterRawExtension(200); err != nil { return err }

// 强类型：解码成自己的结构体
if err := sdk.RegisterExtension(201, iec.Codec{
    Decode: func(d *iec.Decoder, addr uint32, _ iec.FieldLengths) (iec.Object, error) {
        return &vendorValue{IOA: addr, Raw: d.U16()}, d.Err()
    },
    Encode: func(e *iec.Encoder, o iec.Object) error {
        e.U16(o.(*vendorValue).Raw)
        return nil
    },
}); err != nil { return err }
```

`Object` 需要实现 `Addr() uint32` 和导出的 `IECObject()` 标记方法。
完整契约见[扩展报文帧](design/extension-frames.md)。

## 客户端操作

```go
// 读单个信息对象。
a, err := m.Read(ctx, 6001)

// 电度总召。QCC 的 bit 1–6 是 RQT，bit 7–8 是 FRZ：
// CounterQualifier(CounterGeneral, CounterFreeze) 冻结、…CounterRead 读冻结核、
// …CounterReset 复位。
answers, err := m.CounterInterrogate(ctx, station.CounterQualifier(station.CounterGeneral, station.CounterRead))

// 参数 110–113。
err = m.SetParameter(ctx, 24575, iec.ParameterValue{Kind: iec.KindFloat, F: 12.5})
p, err := m.ReadParameter(ctx, 24575)
err = m.ActivateParameter(ctx, 24575, 2)

// 文件传输 120–127。流式接口不整文件入内存：DownloadFileTo 逐段写入 w，
// UploadFileFrom 逐段读。
dir, err := m.FileDirectory(ctx, 0)
data, err := m.DownloadFile(ctx, 0) // 整文件入内存
err = m.UploadFile(ctx, 0, data)
err = m.DownloadFileTo(ctx, 0, file)                       // 逐段
err = m.UploadFileFrom(ctx, 0, size, r, func(sent int) {}) // 逐段
```

## 信息对象视图

```go
for _, o := range outstation.Snapshot() {
    log.Printf("ca=%d ioa=%d type=%s quality=%s cot=%d", o.CA, o.IOA, o.Type, o.Quality, o.COT)
}
if err := outstation.WriteCSV(w); err != nil { return err }
```

## 抓包过滤

```go
rec, err := capture.NewRecorder(capture.Options{
    Filter: &capture.Filter{CA: 1, Types: []iec.TypeID{iec.MSPNA1}, Fields: profile.DL5104.Fields()},
}, sink)
```

## 字段级 trace

```go
fields, err := trace.Frame(pdu, trace.Proto104, profile.DL5104.Fields())
// 每项带 Layer、Name、Offset、Length、Raw、Value。
```

## 从站文件后端

```go
type files struct{ /* List, Read, Write */ }

o, err := sdk.NewOutstation(conn, sdk.OutstationOptions{
    Profile: profile.DL5104,
    CA:      1,
    Files:   files{},
})
```

从站响应 `C_CI_NA_1`、`P_ME_*`、`P_AC_NA_1` 和文件传输 120–127。`Files` 为 nil 时
文件请求回 COT 47。

## 说明

- 被拒绝的请求在拒绝帧到达时就返回，不等 T1：所有激活等待都以 COT 7、COT 10 和
  COT 44–47（未知类型/原因/公共地址/信息对象地址）结束，并返回 `ErrRefused` 并注明原因。
- 电度总召按 QCC 的 FRZ 处理：1 冻结、2 冻结并复位、3 复位，读（FRZ 0）返回冻结核，
  直到下一次冻结或复位。冻结与复位只回一条激活确认，主站收到确认即返回，不等待结束帧。
- 参数按从站保存在内存中，没有持久化层。
- 文件传输按段流式收发；从站带校验和时 `DownloadFile` 会校验。从站拒绝某一步时返回
  `ErrFileRefused`（同时也匹配 `ErrFileTransfer`），在拒绝帧到达时就返回，不等超时——
  包括 g60870 自家从站读不到文件时回的负向 `F_SC_NA_1`。
- 实收字节少于对端声明的段长时返回 `ErrFileGap`，不是校验和失败：丢帧是症状，对端队列
  溢出通常是原因。从站出站队列默认 16384 帧，按默认 200 字节分段足够放下一份 2 MB 文件。
- 文件传输类型带的是数字名（NOF），没有字符串：`FileEntry.NOF` 是列表给出的名字，
  也是 `FileProvider.Read`/`Write` 收到的参数；NOF 0 表示「该地址上的文件」，也就是主站
  不指名文件时发出的值。
