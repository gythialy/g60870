# API 与 SDK 中的扩展帧

> 状态：已在 `iec` 和 `sdk` 中实现；本文档即契约。

## 1. 「扩展帧」的含义

IEC 60870-5-101/-104 把类型标识 1–127 分配给标准 ASDU。
128–255 是私有或厂商扩展。它们走同一条链路，带同样的头部，只在信息元素布局上不同。

本库必须同时满足两项要求：

1. **保留未知帧。** 库未建模的类型的帧必须逐字节往返，使监视器或网关不会破坏它。
2. **允许应用建模自己的类型。** 厂商类型应解码成应用可直接使用的 Go 值，而不是一块
   需要再次解析的不透明字节。

## 2. 三个支持层次

| 层次 | API | 适用场景 |
| --- | --- | --- |
| 不透明 | `iec.RegisterRaw(t)` + `iec.RawObject` | 你只转发或记录该帧。载荷逐字节保留。 |
| 强类型 | `iec.Register(t, iec.Codec{Decode, Encode})` | 你拥有该类型，并希望得到一个 Go 结构体。 |
| SDK | `sdk.RegisterExtension` / `sdk.RegisterRawExtension` | 同上，且无需直接 import `iec` 即可使用。 |

三者都装入同一个进程级注册表。注册是只增的，并拒绝重定义标准类型（`t < 128`）或
已注册的扩展类型。`iec.Unregister` 仅供测试使用。

## 3. `Object` 契约

扩展对象实现与内置对象相同的接口：

```go
type Object interface {
    Addr() uint32
    IECObject()
}
```

`IECObject` 是导出的标记方法。它让该接口对意外的实现保持封闭，同时允许扩展包主动
选择实现。这个标记没有行为；它的存在使 `[]Object` 保持为编解码可以 switch 的联合
类型。

## 4. 强类型编解码

```go
const vendorType iec.TypeID = 200

type vendorValue struct {
    IOA uint32
    Raw uint16
    Sta uint8
}

func (v *vendorValue) Addr() uint32 { return v.IOA }
func (*vendorValue) IECObject()     {}

iec.Register(vendorType, iec.Codec{
    Decode: func(d *iec.Decoder, addr uint32, _ iec.FieldLengths) (iec.Object, error) {
        return &vendorValue{IOA: addr, Raw: d.U16(), Sta: d.U8()}, d.Err()
    },
    Encode: func(e *iec.Encoder, o iec.Object) error {
        v := o.(*vendorValue)
        e.U16(v.Raw)
        e.U8(v.Sta)
        return nil
    },
})
```

规则：

- `Decode` 从信息对象地址**之后**开始；地址由注册表读取并传入。
- `Encode` 只写信息元素；地址由注册表写。
- 返回 `d.Err()`（或检查它），使被截断的载荷在末尾一次性失败。
- 编解码按对象逐个调用。带可变长元素的类型必须正好消耗自己的字节；之后不会对解码器
  做重同步。

## 5. 不透明编解码

```go
iec.RegisterRaw(201)

a := &iec.ASDU{
    Type: 201,
    Cause: iec.Cause{Reason: iec.COTSpontaneous},
    CA: 1,
    Objects: []iec.Object{
        &iec.RawObject{IOA: 7, Data: []byte{0xde, 0xad, 0xbe, 0xef}},
    },
}
```

`RawObject` 消耗其地址之后的每一个字节，因此一个不透明扩展 ASDU 只携带一个对象。
带多个对象的类型需要知道元素长度的强类型编解码。

## 6. SDK 接口面

```go
sdk.RegisterExtension(t, codec) // forwards to iec.Register
sdk.RegisterRawExtension(t)    // forwards to iec.RegisterRaw
```

注册表是进程级的，因此在 `sdk.NewMaster` 或 `sdk.NewOutstation` 之前注册。SDK 不
新增第二个注册表，也不提供按连接的覆盖：同一类型需要不同布局的两条连接必须是不同
进程，或改用不同的类型标识。

## 7. 与配置集的交互

扩展帧使用与标准帧相同的 `FieldLengths`。编解码会收到 `fl` 并可以使用它，但多数
厂商类型是固定元素布局，会忽略它。头部（COT/CA/IOA 宽度）由注册表处理，不由编解码
处理。

## 8. 失败模式

| 条件 | 结果 |
| --- | --- |
| `t < 128` | `ErrReservedType` |
| 编解码缺少 Decode 或 Encode | `ErrUnknownType` |
| 类型已注册 | `ErrReservedType` |
| 解码器截断 | `ErrShortFrame` |
| 强类型编解码收到错误的 Go 类型 | `ErrUnknownType` |
| 未知类型且无编解码 | 不会凭空构造 `RawObject`；`Decode` 返回 `ErrUnknownType` |

## 9. 测试与示例

- `iec/extension_test.go`：不透明往返、标准类型拒绝、错误对象拒绝。
- `examples/extension-frame`：一个完整的强类型编解码，可用
  `go run ./examples/extension-frame` 运行。
- `e2e/interop_test.go`：每个标准帧都经第三方编解码，也经真实 104/101 链路。扩展帧
  不在标准向量集内；示例就是它们的端到端检查。
