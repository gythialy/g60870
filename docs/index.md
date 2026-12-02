---
title: IEC 60870-5-101 and -104 in one Go library
description: Controlling and controlled stations, dual-plane redundancy, non-blocking capture, and a committed performance baseline.
hide:
  - navigation
  - toc
  - footer
---

<section class="g-hero">
<div class="g-wrap">
<div class="g-hero-grid">

<div>
<p class="g-eyebrow">IEC 60870-5-101 · -104 · pure Go · MIT</p>
<h1 class="g-h1">One Go library for<br><span class="g-grad">IEC 60870-5-101 and -104.</span></h1>
<p class="g-lede">Controlling and controlled stations, dual-plane redundancy, non-blocking capture, and a committed performance baseline. One application layer; the two protocols differ only in the link.</p>
<p class="g-actions">
<a class="g-btn g-btn-primary" href="#quick-start">Get started <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h13M13 6l6 6-6 6"/></svg></a>
<a class="g-btn" href="sdk-usage/">Read the docs</a>
</p>
<p class="g-chips">
<span class="g-chip"><span class="g-dot"></span>CI green</span>
<span class="g-chip">v0.2.1</span>
<a class="g-chip" href="https://pkg.go.dev/github.com/gythialy/g60870" aria-label="Go API reference on pkg.go.dev">Go 1.26+ <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 4h6v6M20 4l-9 9M18 14v6H4V6h6"/></svg></a>
<span class="g-chip">No runtime deps</span>
</p>
</div>

<div class="g-frame">
<div class="g-frame-bar"><i></i><i></i><i></i><span>iec104 · station interrogation</span></div>
<div class="g-rows">
<div class="g-row"><em>68</em><b class="g-l-start">START</b><s>1</s></div>
<div class="g-row"><em>0e</em><b class="g-l-start">LEN</b><s>14 octets following</s></div>
<div class="g-row"><em>00 00 00 00</em><b class="g-apci">APCI</b><s>I-frame, N(S) 0, N(R) 0</s></div>
<div class="g-row"><em>64</em><b>C_IC_NA_1</b><s>station interrogation</s></div>
<div class="g-row"><em>01</em><b>VSQ</b><s>1 object, no sequence</s></div>
<div class="g-row"><em>06 00</em><b>COT</b><s>activation, OA 0</s></div>
<div class="g-row"><em>01 00</em><b>CA</b><s>station 1</s></div>
<div class="g-row"><em>14</em><b class="g-qoi">QOI</b><s>20, station interrogation</s></div>
</div>
<p class="g-frame-note"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg><span>No information object address, as the standard defines it — and the address-bearing form some peers still send is accepted too.</span></p>
</div>

</div>
</div>
</section>

<section class="g-features">
<div class="g-wrap">
<p class="g-kicker">What is inside</p>
<h2 class="g-h2">Six layers, one dependency-free module.</h2>
<p class="g-sub">Everything between the socket and your point table is here, and every layer can be used on its own.</p>

<div class="g-cards">

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7h18M3 12h18M3 17h18"/></svg></div>
<h3>IEC 104 link</h3>
<p>I/S/U frames, k/w windows, t1–t3 timers, STARTDT/STOPDT/TESTFR, optional TLS with client certificates.</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 18V6M4 12h8M12 12V6M12 12c0 4 4 6 8 6"/></svg></div>
<h3>IEC 101 link</h3>
<p>FT1.2 framing, balanced and unbalanced modes, FCB/FCV retries, multi-drop polling, and a PTY simulator for tests.</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 10h18M9 10v10"/></svg></div>
<h3>Station layer</h3>
<p>Point store, interrogation, SOE priority queue, select/execute/terminate, parameter block, clock sync.</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 3v6a3 3 0 0 0 3 3h6a3 3 0 0 1 3 3v6"/><circle cx="6" cy="3" r="1.6"/><circle cx="18" cy="21" r="1.6"/></svg></div>
<h3>Redundancy</h3>
<p>Two planes, one active, cold or warm standby, probe-based failover, rate-limited switching, re-interrogation.</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 12h4l2-6 3 12 2-6h7"/></svg></div>
<h3>Capture</h3>
<p>Bounded lock-free ring, rotated record files, replay through the same decoders. Zero cost when switched off.</p>
</article>

<article class="g-card">
<div class="g-card-icon"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 6h16M4 12h10M4 18h7"/><circle cx="19" cy="17" r="2.4"/></svg></div>
<h3>Profiles</h3>
<p>IEC and CSG presets; every timeout, window and field length stays overridable, including a two-octet link address.</p>
</article>

</div>
</div>
</section>

<section class="g-start" id="quick-start">
<div class="g-wrap">
<div class="g-start-grid">

<div>
<p class="g-kicker">Quick start</p>
<h2 class="g-h2">One import, three levels of control.</h2>
<p class="g-sub" style="margin-bottom:1.1rem">The SDK covers the usual case: a master that initialises, interrogates and executes commands. Drop to the link or the ASDU codec when you need the raw frames.</p>
<p class="g-sub" style="margin-bottom:0">Ships as a single module with no runtime dependencies. Tests run against a simulated serial line and a real 104 session.</p>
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
<h2 class="g-h2">Documentation</h2>
<p class="g-sub">Both languages, every page. The design notes carry the decisions and the evidence behind them.</p>

<div class="g-links">

<a class="g-link" href="sdk-usage/">
<h3>SDK guide</h3>
<p>Master, outstation, points, commands, files.</p>
</a>

<a class="g-link" href="design/interop-testing/">
<h3>Interoperability</h3>
<p>What lib60870 and go-iecp5 expect, and where they differ.</p>
</a>

<a class="g-link" href="design/architecture/">
<h3>Architecture</h3>
<p>Layers, state machines, error model, guarantees.</p>
</a>

<a class="g-link" href="design/performance-baseline/">
<h3>Performance</h3>
<p>Allocations per frame, the committed baseline, the gate.</p>
</a>

<a class="g-link" href="development/">
<h3>Development</h3>
<p>Build, test, lint, the four gates before a commit.</p>
</a>

<a class="g-link" href="product/feature-breakdown/">
<h3>Feature breakdown</h3>
<p>Every capability, its issue and its acceptance.</p>
</a>

</div>
</div>
</section>
