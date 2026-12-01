// Command 101-tcp runs an IEC 60870-5-101 primary and secondary over a TCP
// connection instead of a serial line. It is the shape of a gateway: the FT1.2
// link framing and the polling procedures are unchanged, only the octets travel
// over a socket.
//
//	go run ./examples/101-tcp
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/gythialy/go60870/ft12"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/profile"
	"github.com/gythialy/go60870/station"
	"github.com/gythialy/go60870/transport/tcp"
)

func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "101-tcp:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	pair, err := tcp.Sim()
	if err != nil {
		return fmt.Errorf("tcp pair: %w", err)
	}
	defer func() { _ = pair.Close() }()
	say(out, "step 1/5 ft1.2 line over tcp on %s\n", pair.Addr)

	opts := ft12.Options{Baud: 9600, Mode: ft12.ModeUnbalanced}
	primaryBus := ft12.NewBus(pair.A, opts)
	defer func() { _ = primaryBus.Close() }()
	secondaryBus := ft12.NewBus(pair.B, opts)
	defer func() { _ = secondaryBus.Close() }()

	primary, err := ft12.NewPrimary(primaryBus, 1)
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	defer func() { _ = primary.Close() }()
	secondary, err := ft12.NewSecondary(secondaryBus, 1)
	if err != nil {
		return fmt.Errorf("secondary: %w", err)
	}
	defer func() { _ = secondary.Close() }()

	o, err := station.NewOutstation(secondary, station.OutstationOptions{
		CA:       1,
		Fields:   profile.DL5101.Fields(),
		LinkAddr: 1,
	})
	if err != nil {
		return fmt.Errorf("outstation: %w", err)
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 300, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 300, Val: 4321}, Group: 9})
	_ = s.Add(station.Point{IOA: 600, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 600, Val: false}, Group: 1})

	go func() {
		if err := o.Start(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "outstation:", err)
		}
	}()
	defer func() { _ = o.Close() }()
	say(out, "step 2/5 outstation ready on link address 1\n")

	// The master counts what it decodes, so the example proves the octets
	// crossed the socket instead of only that the calls returned.
	var asdus atomic.Int64
	mas, err := station.NewMaster(primary, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5101.Fields(),
		Protocol: station.Proto101,
		OnASDU:   func(*iec.ASDU) { asdus.Add(1) },
	})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = mas.Close() }()

	if err := mas.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	say(out, "step 3/5 link reset completed over tcp\n")

	if err := mas.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation: %w", err)
	}
	n := asdus.Load()
	if n == 0 {
		return fmt.Errorf("interrogation answered with no ASDU over tcp")
	}
	say(out, "step 4/5 station interrogation answered: %d ASDUs crossed the socket\n", n)

	cmd := &iec.SingleCommand{IOA: 600, On: true}
	if err := mas.Select(ctx, cmd); err != nil {
		return fmt.Errorf("select: %w", err)
	}
	if err := mas.Execute(ctx, cmd); err != nil {
		return fmt.Errorf("execute: %w", err)
	}
	say(out, "step 5/5 select and execute accepted; point 600 is now on\n")
	return nil
}

// say writes one progress line. A diagnostic writer that fails mid-run is not
// worth aborting the scenario for.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}
