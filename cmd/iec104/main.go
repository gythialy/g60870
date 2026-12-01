// Command iec104 is a small IEC 60870-5-104 master for debugging an outstation:
// it runs the initialisation sequence, optionally interrogates and optionally
// sends one single command, and prints every ASDU that came back.
//
//	go run ./cmd/iec104 -addr 127.0.0.1:2404 -ca 1 -interrogate
//	go run ./cmd/iec104 -addr 127.0.0.1:2404 -ca 1 -cmd-ioa 6001 -on=false
//
// The exit status is 0 on success, 1 when a step failed and 2 on a bad flag.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/station"
)

const (
	// commandTimeout bounds the whole run: one unreachable outstation is a
	// failure, not a hang.
	commandTimeout = 30 * time.Second
	// maxIOA is the largest encodable information object address: three octets.
	maxIOA = 1<<24 - 1
)

// config is the parsed command line.
type config struct {
	addr        string
	ca          uint16
	cmdIOA      uint32
	on          bool
	interrogate bool
}

func main() { os.Exit(cli(os.Args[1:], os.Stdout, os.Stderr)) }

// cli parses the arguments, runs one session and returns the exit status.
func cli(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("iec104", flag.ContinueOnError)
	fs.SetOutput(errOut)
	addr := fs.String("addr", "127.0.0.1:2404", "outstation address, host:port")
	ca := fs.Int("ca", 1, "common address of the outstation")
	cmdIOA := fs.Int("cmd-ioa", 0, "information object address of one single command; 0 sends none")
	on := fs.Bool("on", true, "state the single command switches the IOA to")
	interrogate := fs.Bool("interrogate", false, "run a station interrogation after initialisation")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *ca < 1 || *ca > math.MaxUint16 {
		_, _ = fmt.Fprintf(errOut, "iec104: -ca %d: a common address is 1..%d\n", *ca, math.MaxUint16)
		return 2
	}
	if *cmdIOA < 0 || *cmdIOA > maxIOA {
		_, _ = fmt.Fprintf(errOut, "iec104: -cmd-ioa %d: an information object address is 0..%d\n", *cmdIOA, maxIOA)
		return 2
	}

	cfg := config{addr: *addr, ca: uint16(*ca), cmdIOA: uint32(*cmdIOA), on: *on, interrogate: *interrogate}
	if err := run(context.Background(), cfg, out); err != nil {
		_, _ = fmt.Fprintln(errOut, "iec104:", err)
		return 1
	}
	return 0
}

// run drives one session and returns the first failure.
func run(parent context.Context, cfg config, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, commandTimeout)
	defer cancel()

	p := &printer{w: out}
	conn, err := apci.Dial(ctx, cfg.addr, apci.Options{})
	if err != nil {
		return fmt.Errorf("dial %s: %w", cfg.addr, err)
	}
	m, err := station.NewMaster(conn, station.MasterOptions{
		CA:       cfg.ca,
		Fields:   iec.IEC104Fields(),
		Protocol: station.Proto104,
		OnASDU:   p.onASDU,
	})
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = m.Close() }()
	p.line("connected to %s, common address %d", cfg.addr, cfg.ca)

	// Start runs STARTDT, a station interrogation and the clock synchronisation.
	if err := m.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	p.line("initialised: STARTDT, interrogation and clock sync, %d ASDUs so far", p.count())

	if cfg.interrogate {
		if err := m.Interrogate(ctx, station.QOIStation); err != nil {
			return fmt.Errorf("interrogation: %w", err)
		}
		p.line("interrogation answered, %d ASDUs so far", p.count())
	}

	if cfg.cmdIOA > 0 {
		cmd := &iec.SingleCommand{IOA: cfg.cmdIOA, On: cfg.on}
		if err := m.Select(ctx, cmd); err != nil {
			return fmt.Errorf("select IOA %d: %w", cfg.cmdIOA, err)
		}
		if err := m.Execute(ctx, cmd); err != nil {
			return fmt.Errorf("execute IOA %d: %w", cfg.cmdIOA, err)
		}
		p.line("command IOA %d %s: selected and executed", cfg.cmdIOA, state(cfg.on))
	}
	return nil
}

// state names the command state.
func state(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// printer serialises the main goroutine and the master's dispatcher onto one
// writer.
type printer struct {
	mu sync.Mutex
	w  io.Writer
	n  int
}

func (p *printer) line(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintf(p.w, format+"\n", args...)
}

// onASDU prints one decoded inbound ASDU.
func (p *printer) onASDU(a *iec.ASDU) {
	p.mu.Lock()
	p.n++
	p.mu.Unlock()

	ioas := make([]string, 0, len(a.Objects))
	for _, o := range a.Objects {
		ioas = append(ioas, fmt.Sprint(o.Addr()))
	}
	p.line("  <- %s cot=%s ca=%d ioa=[%s]", a.Type, a.Cause, a.CA, strings.Join(ioas, " "))
}

// count reports how many ASDUs were printed.
func (p *printer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}
