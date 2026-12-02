---
title: 一个 Go 库，写尽 IEC 60870-5-101 与 -104
description: 主站与被控站、双平面冗余、非阻塞抓包，以及可复现的性能基线。
hide:
  - navigation
  - toc
  - footer
---

<section class="g-hero">
<div class="g-wrap">
<div class="g-hero-grid">

<div>
<p class="g-eyebrow">IEC 60870-5-101 · -104 · 纯 Go · MIT</p>
<h1 class="g-h1">一个 Go 库，<br><span class="g-grad">写尽 IEC 60870-5-101 与 -104。</span></h1>
<p class="g-lede">主站与被控站、双平面冗余、非阻塞抓包，以及可复现的性能基线。共用一套应用层，两个协议的差别只在链路。</p>
<p class="g-actions">
<a class="g-btn g-btn-primary" href="#quick-start">开始使用 <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h13M13 6l6 6-6 6"/></svg></a>
<a class="g-btn" href="sdk-usage/">阅读文档</a>
</p>
<p class="g-chips">
<span class="g-chip"><span class="g-dot"></span>CI 通过</span>
<span class="g-chip">v0.2.1</span>
<a class="g-chip" href="https://pkg.go.dev/github.com/gythialy/g60870" aria-label="pkg.go.dev 上的 Go API 文档">Go 1.26+ <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 4h6v6M20 4l-9 9M18 14v6H4V6h6"/></svg></a>
<span class="g-chip">无运行时依赖</span>
</p>
</div>

<div class="g-frame">
<div class="g-frame-bar"><i></i><i></i><i></i><span>iec104 · 站总召</span></div>
<div class="g-rows">
<div class="g-row"><em>68</em><b class="g-l-start">起始</b><s>1</s></div>
<div class="g-row"><em>0e</em><b class="g-l-start">长度</b><s>后续 14 字节</s></div>
<div class="g-row"><em>00 00 00 00</em><b class="g-apci">控制域</b><s>I 帧，N(S) 0，N(R) 0</s></div>
<div class="g-row"><em>64</em><b>C_IC_NA_1</b><s>站总召</s></div>
<div class="g-row"><em>01</em><b>变量结构</b><s>1 个对象，非顺序</s></div>
<div class="g-row"><em>06 00</em><b>传送原因</b><s>激活，启动站 0</s></div>
<div class="g-row"><em>01 00</em><b>公共地址</b><s>站 1</s></div>
<div class="g-row"><em>14</em><b class="g-qoi">召唤限定词</b><s>20，站总召</s></div>
</div>
<p class="g-frame-note"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg><span>按标准，系统类型不带信息对象地址；对端若仍写成带 3 字节地址的形式，同样接受。</span></p>
</div>

</div>
</div>
</section>

<section class="g-features">
<div class="g-wrap">
<p class="g-kicker">包含什么</p>
<h2 class="g-h2">六层，一个零依赖模块。</h2>
<p class="g-sub">从 socket 到点表之间的每一层都在这里，而且每一层都能单独使用。</p>

<div class="g-cards">

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7h18M3 12h18M3 17h18"/></svg></div>
<h3>IEC 104 链路</h3>
<p>I/S/U 帧、k/w 窗口、t1–t3 定时器、STARTDT/STOPDT/TESTFR，可选带客户端证书的 TLS。</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 18V6M4 12h8M12 12V6M12 12c0 4 4 6 8 6"/></svg></div>
<h3>IEC 101 链路</h3>
<p>FT1.2 帧、平衡与非平衡模式、FCB/FCV 重试、多点轮询，以及可测试用的 PTY 模拟器。</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18M9 10v10"/></svg></div>
<h3>站层</h3>
<p>点表、总召、SOE 优先队列、选择/执行/终止、参数区、对时。</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 3v6a3 3 0 0 0 3 3h6a3 3 0 0 1 3 3v6"/><circle cx="6" cy="3" r="1.6"/><circle cx="18" cy="21" r="1.6"/></svg></div>
<h3>冗余</h3>
<p>双平面单活、冷备与热备、按探测切换、限速保护，切换后自动重总召。</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 12h4l2-6 3 12 2-6h7"/></svg></div>
<h3>抓包</h3>
<p>有界无锁环形缓冲、滚动记录文件、用同一套解码器回放；关闭时零成本。</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 6h16M4 12h10M4 18h7"/><circle cx="19" cy="17" r="2.4"/></svg></div>
<h3>配置集</h3>
<p>IEC 与国网预设；所有超时、窗口、字段长度都可覆盖，包括两字节链路地址。</p>
</article>

</div>
</div>
</section>

<section class="g-start" id="quick-start">
<div class="g-wrap">
<div class="g-start-grid">

<div>
<p class="g-kicker">快速开始</p>
<h2 class="g-h2">一次 import，三层控制。</h2>
<p class="g-sub" style="margin-bottom:1.1rem">SDK 覆盖常见场景：初始化、总召、下发命令。要自己掌控帧的时候，再往下用链路层或 ASDU 编解码。</p>
<p class="g-sub" style="margin-bottom:0">单个模块，无运行时依赖。测试跑在模拟串口和真实 104 会话上。</p>
</div>

<div class="g-code">
<div class="g-code-bar"><span>main.go</span></div>
<pre><code><span style="color:#5c6e8e">$</span> go get github.com/gythialy/g60870

m, err := sdk.NewMaster(ctx, "192.0.2.10:2404", sdk.MasterOptions{
    Profile: profile.DL5104,
    CA:      1,
})
if err != nil { return err }

if err := m.Start(ctx); err != nil { return err }
if err := m.Interrogate(ctx, station.QOIStation); err != nil { return err }</code></pre>
</div>

</div>
</div>
</section>

<section class="g-docs">
<div class="g-wrap">
<h2 class="g-h2">文档</h2>
<p class="g-sub">两种语言，每一页。设计说明里记录了决策和依据。</p>

<div class="g-links">

<a class="g-link" href="sdk-usage/">
<h3>SDK 指南</h3>
<p>主站、从站、点表、命令、文件传输。</p>
</a>

<a class="g-link" href="design/interop-testing/">
<h3>互操作性</h3>
<p>lib60870 与 go-iecp5 的期望，以及它们之间的分歧。</p>
</a>

<a class="g-link" href="design/architecture/">
<h3>架构</h3>
<p>分层、状态机、错误模型与保证。</p>
</a>

<a class="g-link" href="design/performance-baseline/">
<h3>性能</h3>
<p>每帧分配、已提交的基线、门禁怎么挡。</p>
</a>

<a class="g-link" href="development/">
<h3>开发</h3>
<p>构建、测试、lint，提交前的四道门禁。</p>
</a>

<a class="g-link" href="product/feature-breakdown/">
<h3>功能拆解</h3>
<p>每一项能力、对应 issue 与验收标准。</p>
</a>

</div>
</div>
</section>
