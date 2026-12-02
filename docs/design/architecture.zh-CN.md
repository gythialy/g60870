# g60870 架构

> **状态：** 实验性 / 开发中。本文档描述的是*已建成*的架构：凡是经过实测的行为
> 都按实测陈述，其背后的数字见 [`performance-baseline.md`](./performance-baseline.md)。
> 实现过程中发现的偏差必须回写到本文，而不是留给读者自己去发现。

配套文档：[`docs/product/feature-breakdown.md`](../product/feature-breakdown.md)
说明*交付什么*以及如何验收。本文档说明*如何构建*以及为什么这样构建。

---

## 1. 目标与约束

| 目标 | 影响 |
| --- | --- |
| 一个库，两种协议（IEC 60870-5-101 和 -104） | 应用层是共享的；所有协议差异都落在链路层 |
| 可被导入，无运行时依赖 | 核心包只使用标准库；串口传输是独立的子包，同样只使用标准库 |
| 无需硬件即可测试行为 | 时钟可注入；串口是一对 PTY；对端在进程内模拟 |
| 配置而非常量 | 每个超时、窗口和字段长度都取自配置集的值 |
| 记录从不干扰报文 | 抓包是有界的、无锁的旁路 |
| 失败是显式的 | 哨兵错误加带类型的协议错误；没有静默截断，也没有吞掉错误 |
| 在得到证明前保持实验性 | `v0.x`，允许 API 变动，验收由向量和预算定义 |

非目标：IEC 60870-5-102/-103、IEC 61850、IEC 62351、GUI 工具、业务数据建模
（工程单位、告警处理）。

---

## 2. 分层

```
┌───────────────────────────────────────────────────────────────────┐
│ station        master / outstation semantics                       │
│                point store · interrogation · telecontrol · clock   │
│                depends on: iec, link                               │
├───────────────────────────────────────────────────────────────────┤
│ redundancy     one link.Conn over two planes                       │
│                depends on: link  (NOT station)                     │
├───────────────────────────────────────────────────────────────────┤
│ apci (104)                 │ ft12 (101)                            │
│ frames · seq · k/w · t1-3  │ FT1.2 · FCB · class 1/2 · polling      │
│ depends on: link           │ depends on: link                      │
├───────────────────────────────────────────────────────────────────┤
│ link           Conn · Event · SendOptions · State · Stats          │
│                capture tap contract · errors                       │
│ depends on: nothing                                                │
├───────────────────────────────────────────────────────────────────┤
│ iec            TypeID · COT · ASDU · Objects · information elements │
│ depends on: nothing                                                │
└───────────────────────────────────────────────────────────────────┘
        transport: net.Conn · net.Pipe · pseudo-terminal pair · TLS
        (serial is simulated, §8.7; no serial port driver is implemented yet)
```

**依赖规则（在评审中强制执行）：**

1. `iec` 和 `link` 只导入标准库，且彼此*不*导入——`iec` 从不导入 `link`，
   `link` 也从不导入 `iec`。
2. `apci` 和 `ft12` 搬运**不透明的 PDU 字节**。它们不解码 ASDU。
3. `station` 是唯一既解码 ASDU 又驱动链路的层。
4. `redundancy` 在 `link.Conn` 上是泛型的；它通过回调重新执行站初始化，
   而不是导入 `station`。

正是规则 2 让 101 和 104 共用同一个站层：如果链路层能理解 ASDU，那么第二种协议
就需要第二份同样的理解。

---

## 3. 设计决策

| # | 决策 | 被否决的备选方案 | 理由 |
| --- | --- | --- | --- |
| D1 | 链路层只传输不透明字节 | 由链路解码 ASDU 并交付对象 | 保持站层与协议无关；101 和 104 共用它 |
| D2 | `iec.Object` 是按类型结构体实现的密封接口 | 一个通用的 `InformationElement[][]` 容器 | 编译期安全、switch 可穷尽、调用方无需强制转换 |
| D3 | SQ=1 解码为 N 个连续对象，标志位保留 | 专门的序列容器类型 | 调用方看到的是普通对象；重新编码仍逐字节一致 |
| D4 | 每条链路一个单所有者 goroutine，命令经由 channel | 用互斥锁保护共享状态 | 没有交错错误、顺序确定、没有锁顺序问题 |
| D5 | 定时器位于 `Clock` 接口之后 | 直接调用 `time.AfterFunc` | 测试推进时间，而不是睡眠等待 |
| D6 | 会话写入由单个写者 goroutine 串行化 | 调用方在锁内写入 | 部分写入和 flush 顺序集中在一处 |
| D7 | 抓包是有界环形缓冲加一个丢弃计数器 | 无界队列；阻塞式写者；热路径中的 `io.Writer` | 内存有界，且协议路径永远不会阻塞 |
| D8 | 冗余实现 `link.Conn` | 由站层感知平面 | 有无冗余时站层代码完全相同 |
| D9 | 配置集是带 `With` 覆盖的值 | 可变的全局默认值；逐调用 setter 的一锅粥 | 可复制、可 diff、无竞态；冲突在构造时暴露 |
| D10 | 错误是哨兵加 `ProtocolError{layer, fault, detail}` | `fmt.Errorf` 拼出的字符串 | 调用方能区分 `ErrTimeout`、`ErrStopped` 与协议违规 |
| D11 | 101 把一个 `Bus` 多路复用成按地址的链路 | 每个物理端口一条链路 | 一条串行线路承载多个被控站；站层代码看到的是每地址一条链路 |
| D12 | `redundancy` 通过回调重新初始化 | 由冗余导入 station 并自己调用 Interrogate | 保持依赖图无环 |
| D13 | 记录文件是自描述的二进制格式 | 只用 pcapng；纯文本 | 无依赖、紧凑，而且没有配置集的 dump 本来也无法解码 |
| D14 | 示例由 CI 中的 `go vet ./...` 做类型检查，由 `make examples` 编译，自带测试的两个示例由 `go test ./...` 做冒烟测试；它们演示的会话正是 `e2e` 端到端跑的内容 | 把示例当作文档片段 | “在作者机器上能跑”不算验收 |

---

## 4. 包布局与边界

目录树，每个承担边界的文件占一行。测试文件与它测试的代码放在一起；名字本身
已说明用途的文件从略。

```
iec/            application layer: ASDU, objects, information elements
  typeid.go     TypeID, categories, names, reserved ranges
  cot.go        Cause of transmission (reason + PN + Test)
  fieldlen.go   FieldLengths validation
  decoder.go    zero-copy cursor with sticky error
  encoder.go    preallocating cursor
  asdu.go       header + objects encode/decode, SQ handling, the four entry points
  object.go     sealed Object interface and per-type structs, value codecs
  quality.go    quality bit fields
  time.go       CP16Time2a, CP24Time2a, CP56Time2a
  arena.go      per-type object storage for zero-allocation decoding (§5.5)
  registry.go   TypeID -> codec, Register, RawObject
  errors.go

link/           the transport-agnostic contract, and nothing else
  conn.go       Conn, Event, SendOptions, State, Stats, the sentinel errors

apci/           IEC 60870-5-104 link layer
  frame.go      APCI I/S/U encode/decode, resync reader
  conn.go       session state machine, k/w, policies
  timers.go     t1/t2/t3 on top of Clock
  dial.go       Dial / Listen, TLS
  profile.go    the k/w windows and t1-t3 a profile carries

ft12/           IEC 60870-5-101 link layer
  frame.go      single char / fixed / variable frames, checksum
  bus.go        physical channel, frame gap, address multiplexing
  primary.go    reset, polling, FCB, retries, multi-drop
  secondary.go  responses, class 1/2 queues, ACD/DFC
  balanced.go   balanced scheduler
  profile.go    the link procedure, retry budget and t1 a profile carries
  capture.go    the octets of a frame that failed to decode, for the recorder

station/        master and outstation semantics on top of a link
  store.go      concurrent point table, groups, change feed
  master.go     initialisation sequence, command helpers
  outstation.go device model, event emission
  interrogate.go station/group interrogation answering
  command.go    select/execute/terminate state machine
  clock.go      clock synchronisation policies
  queue.go      weighted priority queue
  supervisor.go the optional reconnect supervisor

redundancy/     plane group implementing link.Conn (group, plane, gate, phase,
                policy, clock, errors) — a package of its own, never a child of
                station (§10)

profile/        IEC104, DL5104, IEC101, DL5101, With, Validate
capture/        ring, recorder, self-describing record files, replay, trace
transport/      serial: pseudo-terminal and net.Pipe simulation (no serial port
                driver and no TCP serial gateway yet)
internal/       buildinfo — version stamping, not part of the API
cmd/            debugging CLIs: iec104 (master), replay (record dump)
e2e/            whole-stack sessions: 104 over a socket, 101 over a PTY
examples/       104-pair, 101-pair, redundancy, capture — compiled by
                `make examples`, smoke-tested where a test comes with them (D14)
scripts/        coverage-gate.sh, bench-gate.sh and the committed bench baseline
```

---

## 5. 应用层（`iec`）

### 5.1 数据模型

```go
type ASDU struct {
    Type    TypeID
    Cause   Cause      // reason (6 bits) + PN + Test
    OA      uint8      // meaningful only when COTLen == 2
    CA      uint16
    SQ      bool       // sequence flag, preserved across a round trip
    Objects []Object
}

type Object interface {
    Addr() uint32
    object() // sealed: only this package can implement it
}
```

具体对象只携带标准放在线上的内容。时标是对象上的指针字段（`T *CP56Time2a`），
而不是为每种时间格式各设一个独立对象类型，因此 `M_SP_NA_1`、`M_SP_TA_1` 和
`M_SP_TB_1` 共享同一个形状，同时仍按 `TypeID` 以不同方式编码。

### 5.2 编解码器

两个游标，都不分配内存：

```go
type Decoder struct { b []byte; i int; err error }
func (d *Decoder) U8() uint8       // 0 on error, error is sticky
func (d *Decoder) U16() uint16
func (d *Decoder) Bytes(n int) []byte
func (d *Decoder) Err() error      // single check at the end
```

粘性错误取代了逐字段 `if err != nil` 的噪音；在末尾检查一次既更快，也更难忘记。
编码器写入调用方提供的缓冲区并返回用掉的长度，因此编码一帧不产生任何分配。

### 5.3 序号处理

`Decode` 把 SQ=1 展开为 N 个地址连续的对象，但保留 `SQ == true`。
`Encode` 校验连续性并写出序列形式。重新排列地址的调用方必须清除 `SQ`，否则
编码器返回 `ErrSequenceAddr`——静默重排一个序列会破坏线上的 IOA 寻址。

### 5.4 扩展类型

```go
iec.Register(TypeID(224), iec.Codec{
    Decode: func(d *iec.Decoder, addr uint32, fl iec.FieldLengths) (iec.Object, error),
    Encode: func(e *iec.Encoder, o iec.Object, fl iec.FieldLengths) error,
})
```

标准范围（1–127）不可覆盖；注册表会返回错误。这是有意为之：一个允许调用方
重新定义 `M_SP_NA_1` 的库会产生无法诊断的互操作性故障。

### 5.5 实测：零分配解码

接口类型的 `Object` 会在堆上装箱，因此一个以 `[]Object` 交付对象的已解码 ASDU
要为每个对象付一次分配——除非这些对象来自有类型的存储。该包有四个入口，它们
的区别恰恰在于谁拥有那份存储：

```go
func (a *ASDU) AppendTo(dst []byte, fl FieldLengths) ([]byte, error)
func DecodeArena(dst *ASDU, buf []Object, ar *Arena, b []byte, fl FieldLengths) (*ASDU, error)
func DecodeInto(dst *ASDU, buf []Object, b []byte, fl FieldLengths) (*ASDU, error)
func Decode(b []byte, fl FieldLengths) (*ASDU, error)
```

这些是实测结果，不是预期。在已提交的基准测试集上，`AppendTo` 和 `DecodeArena`
不分配任何内存；`DecodeInto` **按设计**为每个信息对象分配一个装箱对象——它是
给不想保留 arena 的调用方走的便利路径，而正是 D2（密封的 `Object` 接口）使那里
的装箱无法避免；`Decode` 在此之上还要加上对象切片。具体数值、产生它们的方法，
以及仍在零之外的形状（一个时标、一次 `File`/`Raw` 载荷拷贝、一个注册的扩展类型），
见 [`performance-baseline.md`](./performance-baseline.md) §2–§3 及其带日期的更新。
本节记录的是决策，而不是那张表。

**Arena 生命周期规则。** 已解码的 ASDU 指向 arena 和 `buf` 内部，因此两者都必须
比它存活更久：在结果被使用期间，`Arena` 不得再次为同一类型预留，也不得有任何
东西再解码进其中。预留*不同*类型是安全的，而这正是让一个 arena 同时容纳多个
已解码 ASDU 的原因——只有该类型的切片会增长。

**决策：** 编码是零分配；解码在复用缓冲区加已预留 arena 的前提下通过
`DecodeArena` 也是零分配；便利路径的代价是为每个信息对象分配一个装箱对象，
这个代价被接受，而不是被工程手段消除。备选方案——一个全局对象池——会为了
满足基准测试而扭曲 API，因此被否决。

---

## 6. 链路抽象（`link`）

```go
type Conn interface {
    Start(ctx context.Context) error
    Send(ctx context.Context, pdu []byte, opts SendOptions) error
    Recv() <-chan Event
    State() State
    Stats() Stats
    Close() error
}

type SendOptions struct {
    Class   Class  // 101 only: class 1 (events, command responses) or class 2
    NoReply bool   // 101 only: send / no reply (broadcast)
    Addr    uint16 // 101 only: link address; 104 ignores it
}

type Event struct {
    Kind EventKind // Data, LinkUp, LinkDown, TransferStarted, TransferStopped
    PDU  []byte
    Err  error
}
```

`Conn` 有意保持小巧。所有协议相关的东西（窗口、FCB、轮询）都在它之下；
所有语义相关的东西（总召、远动）都在它之上。

**归属：** 一个 goroutine 拥有链路状态。`Send`、`Start` 和 `Close` 向它投递命令
并等待回复；读 goroutine 只做解析和投递。没有任何状态字段被两个 goroutine 触碰，
因此不需要锁来保护协议状态。

**背压：** 入站的 `Recv()` channel 是有界的（默认 1024）。当消费者落后时，读循环
阻塞，这一阻塞会传导到 TCP，或在串口上表现为帧间隔。静默丢弃入站数据永远不是
选项：对端相信它已经送达。

---

## 7. IEC 104 链路（`apci`）

### 7.1 帧

```
I: 68H | L | C1 C2 C3 C4 | ASDU...         L = 4 + len(ASDU), 4 <= L <= 253
S: 68H | 04H | 00 00 | V(R)                acknowledgement only
U: 68H | 04H | 07/0B/13/23/43/83 | 00 00   STARTDT/STOPDT/TESTFR act/con
```

字节 1 的 bit 1 区分格式：`0` = I，`01` = S，`11` = U。序号是 15 位，模 32768，
并在每条新的 TCP 连接上归零。

### 7.2 会话状态

```
             TCP established
                    │
              ┌─────▼─────┐  STARTDT act/con   ┌──────────┐
              │  Stopped  │───────────────────▶│ Transfer │
              │ (default) │◀───────────────────│          │
              └─────┬─────┘   STOPDT act/con   └────┬─────┘
                    │                               │
                    └──────── t1 / TCP failure ─────┘
                                   │
                                   ▼
                                 Closed
```

- 新连接处于 **STOPDT**。在 STARTDT 被确认之前，只能交换 U 帧；`Send` 返回
  `ErrStopped`，且不触碰 socket。
- STARTDT 由控制站发送（§5.5）。为被控站构建的链路是**被动**的（`Options.Passive`，
  或 `SetPassive`，`station.NewOutstation` 会调用后者）：它从不发送 act，`Start`
  在传输就绪后即返回，数据传输从主站的 act 开始。
- 存在未确认的 I 帧或一个 TESTFR 时 `t1` 运行；超时则关闭链路。
- 存在已收到但未确认的 I 帧时 `t2` 运行；超时（或达到 `w`）则发送一个 S 帧。
- 收到或发出任何帧都会复位 `t3`；超时则发送 TESTFR ACT。
- 未确认的发送达到 `k` 时阻塞 `Send`，直到收到确认或 context 被取消。绝不会为了
  满足窗口而丢弃帧。

### 7.3 策略

| 情况 | 默认 | 可配置的替代方案 |
| --- | --- | --- |
| 字节流不以 `0x68` 开头 | 跳过并重新同步，累加 `Stats.Resync` | — |
| 长度在 4..253 之外 | 关闭链路，`ProtocolError` | — |
| 序号缺口 | 关闭链路 | 记录日志并继续（`Strict=false`） |
| 未知或不允许的 TypeID | 以 COT 44 否定确认回复 | 静默丢弃（`DropUnknown`） |
| STOPDT 状态下出现 I/S 帧 | 关闭链路 | — |
| 相互矛盾的策略组合 | 在构造时拒绝 | — |

策略是一个值，在构造时校验一次，绝不在每帧重新读取。

---

## 8. IEC 101 链路（`ft12`）

### 8.1 帧格式

| 格式 | 布局 | 用途 |
| --- | --- | --- |
| 单字符 | `E5H` | 无用户数据的肯定确认 |
| 固定 | `10H · C · A · CS · 16H` | 链路控制（复位、状态、数据请求） |
| 可变 | `68H · L · L · 68H · C · A · ASDU… · CS · 16H` | 用户数据 |

可变帧的 `CS = (C + A + ASDU) mod 256`，固定帧为 `(C + A) mod 256`。最大帧长是
波特率的函数（在 300/600/1200/>1200 bps 时分别为 60/100/200/255 字节）。

### 8.2 控制域

依据 Q/CSG110007-2012 表 3（链路控制域格式），该表复现了 IEC 60870-5-2 §6.1.2，
从 bit 8 到 bit 1 依次为：

| 位 | 下行（启动站） | 上行（从动站） |
| --- | --- | --- |
| 8 | RES = 0 | RES = 0 |
| 7 | 1（启动站） | 0（从动站） |
| 6 | FCB | ACD（有 1 级数据待传） |
| 5 | FCV | DFC（缓冲区满） |
| 4..1 | 功能码 | 功能码 |

> 该映射经过验证，而非假设：两个方向上每个功能码、以及两个标志位的置位与清零，
> 都以字面八位组的形式钉死在 [`ft12/control_test.go`](https://github.com/gythialy/g60870/blob/main/ft12/control_test.go) 中
> （`TestCtrlGoldenPrimary`、`TestCtrlGoldenSecondary`），并且每个用例都在两种帧
> 格式上做了往返。控制域位序颠倒是最典型的 101 互操作性缺陷；在这里它会让一个
> 测试失败，而不是让一次投运失败。

### 8.3 总线与寻址

一条物理通道承载多个被控站。总线负责组帧、校验和、帧间间隔和半双工方向；
每个地址成为自己的 `link.Conn`：

```go
pair := serial.Sim()  // any io.ReadWriter; transport/serial is the simulated one
bus := ft12.NewBus(pair.A, ft12.Options{Baud: 9600, Mode: ft12.ModeUnbalanced})
l1, _ := ft12.NewPrimary(bus, 1)   // one link.Conn per station address
```

链路地址默认是一个八位组，当线路如此要求时用两个：`Options.AddrLen`（或通过
`OptionsFromProfile` 取配置集的 `LinkAddrLen`）设定宽度，`Frame.Addr` 是 `uint16`，
而可变帧的长度字节把地址八位组也算进去，因此两八位组地址对应
`L = len(ASDU) + 4`。帧在该字段上并不自描述——可变帧的长度无法把地址八位组与
ASDU 分开——所以宽度是两端的线路配置，而编解码器会拒绝放不下的地址，而不是把它
收窄。`profile.IEC101` 出厂为一个八位组，也就是标准的默认值；需要两个的地区配置
设置 `LinkAddrLen`，得到的正是编解码器真能产出的帧。

这就是 D11：没有它，每条站层代码路径都得了解多点轮询。

### 8.4 非平衡启动站

```
reset (FC=0) ──▶ ack ──▶ ready
   │
   ├─▶ FC=11 poll class 2 ──▶ FC=8 data  |  FC=9 no data
   │        └─ ACD=1 ──▶ FC=10 poll class 1 ──▶ repeat until ACD=0
   ├─▶ command ──▶ FC=3 send/confirm ──▶ FC=0/1
   └─▶ idle past t3 ──▶ FC=9 request link status
```

- 每次成功的需确认交换之后 FCB 翻转；重试时 FCB 保持不变，这样从动站能识别出
  重复帧并重复它上一次的回答。
- 六次尝试失败后链路降级为状态轮询；持续失败会禁用该站，但不阻塞总线上的其他
  地址。
- 调度器是轮转式的，并设有公平上限：一个死站不能吃掉轮询预算。

### 8.5 非平衡从动站

从不主动发起。维护两个队列：

| 队列 | 内容 | 信号 |
| --- | --- | --- |
| 1 级 | 事件、变化、SOE、命令响应、初始化结束 | 非空时 ACD = 1 |
| 2 级 | 总召响应、循环数据、后台扫描 | 每个 FC=11 一帧 |

两个队列都有数据时用 1 级数据应答 FC=11（1 级优先），缓冲区满时置 DFC，FCB 未
变化时重复上一次的响应。

### 8.6 平衡模式

由 `Options.Mode` 选择。两个站都可以发起；每个方向维护自己的 FCB。争用由帧间隔
规则化解：刚发送过的站让出线路一个间隔，之后才能再次发起。

### 8.7 模拟串口

`transport/serial.Sim()` 返回一对 PTY。两个 `ft12` 端点接到它上面，于是帧间间隔、
换向和方向控制都在 CI 中被真正执行。没有 PTY 时，测试退回到 `net.Pipe` 并跳过
时序断言。永远不需要硬件。

---

## 9. 站层（`station`）

### 9.1 点表

```go
type Point struct {
    IOA   uint32
    Kind  ValueKind
    Value any
    Group int       // interrogation group 1..16
    TS    time.Time
}
```

快照在读锁下拷入一个切片并返回；持有锁期间不发生任何 IO。变化通知经由有界
channel，绝不由写路径直接回调进点表。

### 9.2 总召

```
master                       outstation
  │  C_IC_NA_1 ACT QOI=20  ──▶
  │  ◀── ACTCON
  │  ◀── data SQ=1 COT=20 (N frames, 127 objects or frame-limit bound)
  │  ◀── ACTTERM
```

一个进行中标志用标准的“未知”原因拒绝第二次总召，而不是把两个回答交错在一起。
分组总召（QOI 21..36）使用同一状态机，外加一个分组过滤器。

### 9.3 远动

```
Idle ──select──▶ Selected(addr, cmd, deadline)
Selected ──execute(match)──▶ Executed ──ACTTERM──▶ Idle
Selected ──timeout──▶ Idle
any      ──mismatch / not controllable──▶ negative confirmation ──▶ Idle
```

被选中的命令（值、限定词和 IOA）会被保存，并在执行时比较。当配置集或点允许时，
直接执行模式跳过选择状态。

### 9.4 初始化

| 协议 | 时序 |
| --- | --- |
| 104 | TCP → STARTDT → 总召 → 对时 |
| 101 | 链路复位 → 复位用户进程 → `M_EI_NA_1` → 总召 → 对时 |

每一步都有名字。失败时返回 `InitError{Step: "interrogation", Err: ...}`，而不是
一个裸露的超时。

### 9.5 自身不带 goroutine 的主站

`Master` 是 `link.Conn` 之上的一层薄协调器：`Send` 是同步的，顺序由链路的单一
写者保证。唯一长期运行的部件是可选的自动重连监控器，它是一个带显式 `Close` 的
goroutine。

---

## 10. 冗余

```
                 ┌─────────────────────────────────────┐
  link A ───────▶│  group (implements link.Conn)       │──────▶ station.Master
  link B ───────▶│  one active, one standby            │
                 └─────────────────────────────────────┘
```

不变量（在测试中断言，而不只是写在文档里）：

1. 任一时刻最多只有一个平面是活动的。
2. 只有活动平面可以启动数据传输、发起总召或发送命令。
3. 在重新总召完成之前，不发布任何切换前的点值。
4. 故障切换是限速的（`Tdwell`、`TminGap`），并要求连续 `N` 次失败。

故障切换顺序：静默活动平面 → 冻结入站队列 → 关闭或降级它 → `Start` 备用平面 →
通过注入的回调（D12）重新执行初始化 → 发布刷新事件。值带有世代标记；点表以原子
方式替换世代，而不是逐点合并。

文档化的默认值（全部可配置，无一硬编码）：连续失败 `N = 3`、`Tstale = 90 s`、
`Tprobe = 20 s`、`Tdwell = 30 s`、`TminGap = 60 s`。它们是现场调参的起点，
不是协议要求。

被强制执行的顺序、不变量清单、L1–L4 判据以及阶段/事件表都在 `redundancy` 的包
文档里，紧挨着实现它们的代码（`go doc github.com/gythialy/g60870/redundancy`），
默认值是 `redundancy/policy.go` 中的常量；本节不再重复。也没有可发布的墙钟故障
切换数字：组接受一个可注入的时钟，测试用假时钟驱动它，因此被测量和断言的是顺序
——每 `N` 次连续失败恰好一次切换、`TminGap` 之内不切换、每次切换恰好执行一次
初始化——而不是流逝时间。

---

## 11. 抓包

```
protocol goroutine ──┬──▶ socket
                     │
                     └─(copy ≤255 B + publish seq)─▶ ring ──▶ writer goroutine ──▶ file
                          never blocks                bounded        formats + fsync
```

- 环形槽位预先分配，并带有一个已发布的序号；生产者推进 CAS 计数器，最后写入
  序号。写者读取之前已被覆盖的槽位由序号不匹配检出，并计入丢弃。
- 关闭时：一次原子加载。开启时：一次 memcpy 加一次 CAS。目标 ≤200 ns/帧、
  零分配，由 `-benchmem` 验证。
- 记录器在线路边界上以原始字节被调用，因此解码失败的帧同样会被记录——那些正是
  现场工程师需要的。
- 文件是自描述的（magic、version、profile、链路标识），并按大小和时间轮转。
  磁盘满时降级为丢弃并发出告警事件；它绝不会让链路失败。
- 回放把记录重新送入解码器或一条模拟链路。

---

## 12. 配置

```go
type Profile struct {
    COTLen, CALen, IOALen int
    T0, T1, T2, T3        time.Duration
    K, W                  int
    Port                  int
    LinkAddrLen           int
    Mode                  Mode
    MaxRetries            int
    RequireCAHighZero     bool
}
```

- `profile.IEC104`、`DL5104`、`IEC101`、`DL5101` 都是值；`With` 返回一个副本。
- `Validate` 在构造时拒绝跨字段违规（`t2 >= t1`、`t3 < t1`、`w > k`）和越界值
  （字段宽度、`t1`、链路地址长度、端口），并在消息中点出违规的字段和值。
- 解析顺序是默认值 → 文件 → 显式覆盖；出现冲突时报出该字段和全部三个值。
  未知字段默认是错误。
- 任何包都不得内嵌协议默认值。T3 的评审清单明确规定要 grep `profile` 之外的
  数字字面量（15000、20000、2404）。

---

## 13. 并发与生命周期

| goroutine | 数量 | 负责 |
| --- | --- | --- |
| 链路状态机 | 每条链路 1 个 | 全部协议状态 |
| 链路读端 | 每条链路 1 个 | 传输的读侧 |
| 链路写端 | 每条链路 1 个 | 写侧、flush 顺序 |
| 被控站分发器 | 每个被控站 1 个 | ASDU 处理、事件发出 |
| 抓包写者 | 每个记录器 1 个 | 文件格式化与 IO |
| 重连监控器 | 每个主站 0..1 个 | 退避与重新初始化 |

= 每条链路四个 goroutine（启用抓包时五个），这为每条空闲连接的内存设了上界。

关闭规则：`Close` 是幂等的，它取消 context、关闭传输、等待各 goroutine 结束，
然后才报告 `LinkDown`。定时器在最终事件发出之前被停止，因此没有定时器能打进一条
已关闭的链路。每个包的测试都运行 `goleak`。

---

## 14. 错误、日志、可观测性

```go
var (
    ErrClosed, ErrStopped, ErrTimeout, ErrStandby error
    ErrChecksum, ErrShortFrame, ErrBadLength, ErrUnknownType error
    ErrSequenceAddr, ErrWindowFull, ErrNotPermitted error
)

type ProtocolError struct {
    Layer  string // "iec", "apci", "ft12"
    Fault  string
    Cause  COT
    Detail string
}
```

- 调用方用 `errors.Is` 分类；上下文（哪一帧、哪一步）来自对 `ProtocolError` 或
  `InitError` 使用 `errors.As`。
- 日志使用 `log/slog`，带每链路属性（`proto`、`role`、`addr`）。凭据和密钥从不
  记录；TLS 错误记录的是校验结果，而不是密钥材料。
- 帧跟踪复用抓包通道，因此一个被阻塞的终端不会拖住链路。
- `Stats` 计数器是原子的，读取无需加锁。

---

## 15. 性能架构

| 路径 | 预算 | 机制 |
| --- | --- | --- |
| 单对象编码 | 0 次分配，≤500 ns | 预分配缓冲区，写入时无接口装箱 |
| 帧编解码（APCI/FT1.2） | ≤200 ns | 游标算术，无反射 |
| 开启抓包 | ≤200 ns，0 次分配 | 环形槽位拷贝，生产者中不做格式化 |
| 每链路吞吐 | ≥20k ASDU/s | 单一写者、批量 flush、无逐帧分配 |
| 空闲链路内存 | ≤64 KB | 固定缓冲区，无逐帧增长 |

上面的预算是契约；对照预算的实测值提交在
[`performance-baseline.md`](./performance-baseline.md) 中，那里是这些数字的唯一
归宿。那里的实测结果是：APCI 帧解析与追加为每帧 2.4–4.2 ns，零分配；
`(*ASDU).AppendTo` 编码不分配；`DecodeArena` 解码不分配。

权衡落在解码这一侧，§5.5 已经说明：`DecodeArena` 是零分配路径，`DecodeInto` 按
设计（D2）为每个信息对象分配一个装箱对象，`Decode` 还要额外分配对象切片。让一个
arena 存活是调用方的选择，而不是某个隐藏的全局对象，arena 的生命周期规则就是
这一选择的代价。

---

## 16. 测试架构

```
              ┌──────────────────────────────┐
   T13 perf   │ benchmarks, benchstat        │
              ├──────────────────────────────┤
       T7     │ examples smoke (CI)          │
              ├──────────────────────────────┤
   T6, T11    │ scripted peer, fault injection│
              ├──────────────────────────────┤
   T4, T5     │ state machine, fake clock     │
              ├──────────────────────────────┤
   T1-T3      │ vectors, negative cases, fuzz │
              └──────────────────────────────┘
```

- **假时钟**：`Clock` 返回由测试显式推进的定时器。状态机测试中没有 `time.Sleep`；
  带 sleep 的测试在评审中被驳回。
- **脚本化对端**：一个读取期望字节并写入脚本化响应的 goroutine，于是测试可以
  断言“链路按此顺序发出的正是这些字节”。
- **PTY**：无需硬件即可跑 101 端到端；PTY 不可用时时序断言被跳过，而不是静默
  通过。
- **模糊测试**：每个解析器一个目标，种子取自测试中写下的字面帧，而不是向量语料，
  因为种子必须是一个良构或故意畸形的字节串，而不是一个 ASDU：
  `FuzzDecode` 在 [`iec/fuzz_test.go`](https://github.com/gythialy/g60870/blob/main/iec/fuzz_test.go)（ASDU；它接受的帧
  必须能重新编码、并再次解码出相同的类型和对象数）、`FuzzParse` 在
  [`apci/frame_test.go`](https://github.com/gythialy/g60870/blob/main/apci/frame_test.go)（任意 APCI 八位组；被接受的帧
  必须重新编码为它原本来自的那些字节）以及 `FuzzReadFrame` 在
  [`ft12/fuzz_test.go`](https://github.com/gythialy/g60870/blob/main/ft12/fuzz_test.go)（FT1.2 八位组，同样的重编码
  规则）。`make fuzz` 运行 `go test -list '^Fuzz'` 找到的一切，因此往某个包里新增
  一个目标会被自动接管，无需改动这里。
- **不变量**被直接断言：只有一个活动平面、刷新之前不发布任何值、`Close` 之后
  没有残留 goroutine。

---

## 17. 安全

| 面 | 措施 |
| --- | --- |
| 104 传输 | 可选的 TLS，带服务端与客户端证书；拒绝原因会被报告 |
| 记录的流量 | 文件权限为 `0600`；单个记录文件内含控制命令 |
| 日志 | info 级别下不含凭据、密钥或完整帧转储 |
| 远动 | 除非显式另行配置，强制执行先选择后执行 |
| 输入 | 每次分配前都校验长度；模糊目标的种子语料在每次 CI 运行中作为普通测试执行，`make fuzz` 则真正运行它们（`FUZZTIME`，默认 30 s） |

IEC 62351（TCP 之上的端到端安全）不在范围内；TLS 钩子就是它将来接入的边界。

---

## 18. 演进

- 在两种协议和站层通过验收之前保持 `v0.x`；破坏性变更随附一条说明，写在促成它的
  issue 中。
- 扩展点即是契约：类型注册表、传输（`io.ReadWriter`）、策略值、日志/指标钩子。
  其他任何东西都可能变化。
- 配置集是数据，因此新增一个地区配置集永远不会触碰协议代码。
- 弃用政策从 `v1.0` 开始。

---

## 19. 决策与仍未解决的问题

已解决：

| 问题 | 决策 |
| --- | --- |
| 零分配解码 | 编码 0 分配；`DecodeArena` 0 分配；`DecodeInto` 按设计为每个对象分配一个装箱对象；便利的 `Decode` 还要加上对象切片（§5.5） |
| 101 控制域位序 | 对照 Q/CSG110007-2012 表 3 钉死在 `ft12/control_test.go` 中，两个方向、每种位组合（§8.2） |
| 冗余默认值 | `N=3`、`Tstale=90s`、`Tprobe=20s`、`Tdwell=30s`、`TminGap=60s`，全部可配置（§10） |
| 覆盖率阈值 | 每个包 80%，apci/ft12/station 状态机 90% 分支覆盖率 |
| 基准门禁 | 前两个版本为提示性，之后为阻断性 |
| CSG 扩展类型 | 仅保留扩展点（F1.7）；实现等待样本帧 |

仍未解决：

1. CSG 扩展类型的 ID 和编码（计划值曲线、时钟偏差）——只有实现该扩展时才需要；
   需要先拿到样本帧。

---

## 20. CI 流水线

| 作业 | runner | 用途 |
| --- | --- | --- |
| `changes` | ubuntu | 一次性地判断代码是否变化；路径过滤的唯一来源 |
| `lint` | ubuntu | 来自预编译二进制的 golangci-lint v2 |
| `test` | ubuntu | `go vet`、带覆盖率的 `go test -race` |
| `ci` | ubuntu | 聚合门禁；分支保护唯一应要求的检查 |

路径过滤放在 `changes` 里，而不是放在 `on.paths-ignore` 里：被 `paths-ignore`
跳过的工作流永远不会报告它的检查，于是一个必需检查会一直处于 pending 状态并阻塞
合并。聚合的 `ci` 作业总会运行，并在重作业被有意跳过时通过。

Pull request 会取消被取代的运行；`main` 从不取消，因此每个可能成为发布的提交都
得到完整验证。
