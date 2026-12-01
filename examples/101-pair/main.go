// Command 101-pair runs an IEC 60870-5-101 primary and secondary over a
// simulated serial line: no hardware, no serial port.
//
//	go run ./examples/101-pair -mode unbalanced
//	go run ./examples/101-pair -mode balanced
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/gythialy/go60870/ft12"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/profile"
	"github.com/gythialy/go60870/station"
	"github.com/gythialy/go60870/transport/serial"
)

func main() {
	mode := flag.String("mode", "unbalanced", "unbalanced or balanced")
	flag.Parse()

	if err := run(context.Background(), *mode); err != nil {
		fmt.Fprintln(os.Stderr, "101-pair:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, mode string) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	m := ft12.ModeUnbalanced
	if mode == "balanced" {
		m = ft12.ModeBalanced
	}
	opts := ft12.Options{Baud: 9600, Mode: m}

	pair := serial.Sim()
	if !pair.PTY {
		fmt.Println("note: pseudo-terminals unavailable, using an in-memory pipe")
	}
	fmt.Printf("step 1/5 simulated serial line ready (pty=%v, mode=%s)\n", pair.PTY, mode)

	primaryBus := ft12.NewBus(pair.A, opts)
	secondaryBus := ft12.NewBus(pair.B, opts)

	primary, err := ft12.NewPrimary(primaryBus, 1)
	if err != nil {
		return fmt.Errorf("primary: %w", err)
	}
	secondary, err := ft12.NewSecondary(secondaryBus, 1)
	if err != nil {
		return fmt.Errorf("secondary: %w", err)
	}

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
	fmt.Println("step 2/5 outstation ready on link address 1")

	mas, err := station.NewMaster(primary, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5101.Fields(),
		Protocol: station.Proto101,
	})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = mas.Close() }()

	if err := mas.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	fmt.Println("step 3/5 link reset and station interrogation completed")

	if err := mas.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation: %w", err)
	}
	fmt.Println("step 4/5 interrogation answered over the simulated line")

	cmd := &iec.SingleCommand{IOA: 600, On: true}
	if err := mas.Select(ctx, cmd); err != nil {
		return fmt.Errorf("select: %w", err)
	}
	if err := mas.Execute(ctx, cmd); err != nil {
		return fmt.Errorf("execute: %w", err)
	}
	fmt.Println("step 5/5 select and execute accepted; point 600 is now on")

	_ = primary.Close()
	_ = secondary.Close()
	return nil
}
