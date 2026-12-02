# API 与 SDK 设计提案（g60870）

> 状态：提案。这里的内容尚未实现；本文档是代码落地之前需要评审的契约。配套文档：
> `architecture.md`（如何构建）、`feature-breakdown.md`（交付什么）。

## 1. 问题

目前公开接口是扁平的：每个调用方都要手工拼装 `apci.Dial` + `station.NewMaster` +
`capture.NewRecorder` + `redundancy.NewGroup` + supervisor。这样做正确且灵活，但
80% 的场景（一个主站、一个被控站、可选冗余）需要约 40 行装配代码，而每个用户都
要抄一遍。与此同时，对需要字节级精确控制、自定义传输或非标准配置集的用户，底层
接口（`iec.Decoder`、`apci.Frame`、`ft12.Bus`）必须保持可达。

目标：**SDK 用几行代码覆盖常见场景；下层 API 保持完全可定制，并且从不隐藏任何
旋钮。**

## 2. 三个层次

```
Tier 3  iec / link / apci / ft12 / capture / redundancy / profile
        raw codec, framing, transport contract — full control, no defaults

Tier 2  station (Master, Outstation, Store, Queue, Supervisor)
        semantics on top of a link.Conn — protocol-agnostic

Tier 1  sdk (new package)  ← this proposal
        one-liner constructors that wire Tier 2 + Tier 3 with sensible defaults
```

规则：

1. 第 1 层是对第 2/3 层的**纯组合**。它不新增任何行为、状态机或 goroutine。如果
   某个特性无法在第 2/3 层表达，它就不属于第 1 层。
2. 第 1 层从不隐藏第 2/3 层的选项。它设置的每个选项都有文档化的逃生通道：传入
   你自己的 `link.Conn`、你自己的 `capture.Recorder`、你自己的 `profile.Profile`，
   或者干脆下到第 2 层。
3. 第 1 层是可选的。删掉 `sdk/` 之后，`go build ./...` 仍必须通过。

## 3. 第 1 层的形态（提议）

```go
package sdk

// Master: dial + station + (optional) capture + (optional) redundancy + supervisor.
func NewMaster(ctx context.Context, addr string, opts MasterOptions) (*Master, error)

type MasterOptions struct {
    Profile   profile.Profile   // default profile.IEC104
    Logger    *slog.Logger      // default slog.Default()
    Recorder  *capture.Recorder // nil = off (capture is nil-tolerant everywhere)
    Redundancy *RedundancyOptions // nil = single plane
    Supervisor *SupervisorOptions // nil = off
    Clock     apci.Clock         // nil = apci.SystemClock()
    // Escape hatches:
    Dialer    func(context.Context, string, apci.Options) (*apci.Conn, error) // nil = apci.Dial
    Conn      link.Conn          // if set, Dialer/addr are ignored
}

type Master struct { /* embeds *station.Master + link.Conn + lifecycle */ }
func (m *Master) Start(ctx context.Context) error   // STARTDT, interrogation, clock sync
func (m *Master) Stop(ctx context.Context) error
func (m *Master) Conn() link.Conn
func (m *Master) Station() *station.Master
```

```go
func NewOutstation(l link.Conn, opts OutstationOptions) (*Outstation, error)
type OutstationOptions struct {
    Profile profile.Profile
    Logger  *slog.Logger
    // point registration helpers
    Points []station.Point
}
func (o *Outstation) Run(ctx context.Context) error
```

```go
type RedundancyOptions struct {
    SecondaryAddr string
    Policy        redundancy.Policy // default: cold standby, probe off
    Initialise    func(context.Context, link.Conn) error // default: station initialisation
}
```

## 4. 要在第 2 层补充的易用性（不只是第 1 层）

这些正是让第 1 层变得必要的缺口；在第 2 层修好它们能惠及所有人：

1. **`station.Master.Start(ctx)`** —— 已作为文档化的序列存在（STARTDT、总召、
   对时）。把它做成单个方法，并通过 `MasterOptions.InitSteps` 让顺序和超时可
   配置。
2. **`station.Outstation.Run(ctx)`** —— 阻塞直到 ctx 被取消，期间排空事件并应用
   变更；目前调用方要自己写这个循环。
3. **抓包自动装配** —— `apci.Options{Recorder}` 与 `ft12.Options{Recorder}` 已经
   接受 recorder；为 nil 的情况写文档并加测试（本来就容忍 nil）。增加便利的
   `capture.RecorderFromDir(dir)`。
4. **冗余包装助手** —— `redundancy.Wrap(primary, secondary, policy)` 返回
   `link.Conn`，这样无论有没有冗余，station 代码都完全一样（D8），调用方也不必
   碰 `Group` 的内部。
5. **配置集覆盖的易用性** —— `profile.With(...)` 已经是函数式的；增加
   `profile.MustValidate` 以及 `Profile` 上的 `Validate()` 错误返回，让坏配置集
   在构造时失败，而不是等到第一帧。
6. **哨兵错误分类** —— `errors.Is(err, link.ErrTimeout)` 已经可用；增加
   `ProtocolError.Is(target)`，让 `errors.Is(err, apci.ErrBadLength)` 在包装之后
   仍然可用。

## 5. 扩展点（必须保持可达）

| 关注点 | 钩子 |
| --- | --- |
| 自定义传输 | `apci.NewConn(rw, opts)` / `ft12.NewBus(rw, opts)` 接受任意 `io.ReadWriter` |
| 自定义时钟 | `apci.Options.Clock`（测试中推进时间） |
| 自定义抓包接收端 | `capture.Sink` 接口 + `capture.NewRecorder(opts, sinks...)` |
| 自定义 TypeID 编解码器 | `iec.Register(typeID, codec)` / `sdk.RegisterExtension` —— 见[扩展帧](extension-frames.md) |
| 自定义配置集 | `profile.Profile{...}` + `Validate()` |
| 自定义冗余策略 | `redundancy.Policy` 结构体（所有字段公开） |
| 自定义日志 | 每个 Options 结构体上都有 `*slog.Logger` |
| 自定义初始化顺序 | `MasterOptions.InitSteps []InitStep` |

除 TypeID 注册表之外没有全局状态（该注册表只追加，并且在 `init()` 期间并发注册
是安全的）。

## 5.5 字段长度与字节序配置

IEC 60870 的各地区配置集在传送原因、公共地址和信息对象地址各占多少字节（1 或
2）上不同。API 必须把它做成一等的、可覆盖的设置，而不是编译期常量：

- `iec.FieldLengths{COT, CA, IOA int}` 是唯一真源；每个编码器/解码器都接收它（或
  接收携带它的 `profile.Profile`）。
- 每个 Options 结构体（`apci.Options`、`ft12.Options`、`station.MasterOptions`、
  `station.OutstationOptions`、`sdk.MasterOptions`）都内嵌
  `Fields iec.FieldLengths` **和** `Profile profile.Profile`。解析顺序：显式的
  `Fields`（若非零）覆盖 `Profile.Fields`；若两者都为零，则应用 `profile.IEC104` /
  `profile.IEC101` 的默认值。这就是“有默认值、可覆盖”。
- `profile.WithFields(cot, ca, ioa)` 仍是声明式的做法；Options 上的 `Fields` 是
  给在运行时构建配置集的调用方用的命令式逃生通道。
- 字节序由标准固定（线上为小端），**不**可配置；只有字段*长度*可配置。暴露字
  节序旋钮会招来非标准帧，因此刻意不提供。如果调用方确实需要不同的字节序，就
  下到第 3 层直接编码原始字节。
- 校验：`Profile.Validate()`（以及 `iec.FieldLengths.Validate()`）在构造时拒绝为零
  或越界的长度，让错误的覆盖快速失败，而不是产生损坏的帧。

## 6. 第 1 层绝不能做的事

- 除第 2/3 层已经启动的 goroutine 之外，不再隐藏任何 goroutine。
- 除 `Supervisor`（需显式启用）之外不做重试。
- 除配置集自带的超时之外没有默认超时。
- 不用反射、不用代码生成、公开签名中不用 `interface{}`。
- 不新增与 `station.Master` 等重复的导出类型；内嵌它们。

## 7. 迁移 / 兼容性

- 所有现有包保持其导入路径与签名。第 1 层是增量的。
- `README` 中的“用法”片段（当前标记为“无法编译”）在第 1 层落地后成为 `examples/`
  中真实、可编译的示例，并由 CI 编译（D14）。
- `go.mod` 模块路径不变。

## 8. 验收标准（针对实现，而非本文档）

1. `examples/104-pair` 与 `examples/101-pair` 按第 1 层重写，仍由 `make examples`
   编译，并由 `go test ./...` 做冒烟测试。
2. 新增示例 `examples/sdk-master` 与 `examples/sdk-outstation`，在没有硬件的情况下
   通过 `net.Pipe` 端到端构建并运行。
3. `Master.Start` / `Outstation.Run` / `redundancy.Wrap` 有测试覆盖。
4. `go doc github.com/gythialy/g60870/sdk` 渲染出完整、可读的参考文档。
5. 无回归：`make test-race`、`make cover-gate`、`make lint`、`make bench-gate`、
   `make fuzz` 全部通过；覆盖率下限不变。
6. 在写任何代码之前，API 评审（本文档）已获批准。

## 9. 待决问题

- 第 1 层应该放在 `sdk/`，还是作为 `station/` 中的构造函数（例如
  `station.NewMasterFromAddr`）？独立包让 `station` 专注于语义；放在 `station`
  里的构造函数则避免新增一个导入。**建议：独立的 `sdk/` 包**，因为它跨包组合。
- `Master.Start` 应该阻塞，还是在 STARTDT 之后返回？**建议：阻塞直到初始化完成
  或 ctx 被取消**，与当前文档化的序列一致。
- 冗余默认：冷备用还是热备用？**建议：冷备用**（当前默认），只有
  `RedundancyOptions.Warm = true` 时才热备用。

---

实现之前需要批准。回复你想要修改的条目，或回复“approved”表示同意继续。
