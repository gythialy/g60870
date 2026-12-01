// Command 104-pair runs an IEC 60870-5-104 outstation and a master in one
// process: listen, initialise, interrogate, telecontrol, then stop.
//
//	go run ./examples/104-pair
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/profile"
	"github.com/gythialy/go60870/station"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "104-pair:", err)
		os.Exit(1)
	}
}

func run(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	opts := apci.Options{}

	ready := make(chan struct{})
	ln, err := apci.Listen(ctx, "127.0.0.1:0", opts, func(c *apci.Conn) {
		go serve(ctx, c, ready)
	})
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = ln.Close() }()
	fmt.Println("step 1/5 outstation listening on", ln.Addr())

	conn, err := apci.Dial(ctx, ln.Addr().String(), opts)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	m, err := station.NewMaster(conn, station.MasterOptions{CA: 1, Protocol: station.Proto104, Fields: profile.DL5104.Fields()})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = m.Close() }()
	fmt.Println("step 2/5 connected")

	select {
	case <-ready:
	case <-ctx.Done():
		return errors.New("outstation did not become ready")
	}

	if err := m.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	fmt.Println("step 3/5 STARTDT, interrogation and clock sync completed")

	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation: %w", err)
	}
	fmt.Println("step 4/5 station interrogation answered")

	cmd := &iec.SingleCommand{IOA: 6001, On: true}
	if err := m.Select(ctx, cmd); err != nil {
		return fmt.Errorf("select: %w", err)
	}
	if err := m.Execute(ctx, cmd); err != nil {
		return fmt.Errorf("execute: %w", err)
	}
	fmt.Println("step 5/5 select and execute accepted; point 6001 is now on")

	return nil
}

func serve(ctx context.Context, c *apci.Conn, ready chan<- struct{}) {
	defer func() { _ = c.Close() }()

	o, err := station.NewOutstation(c, station.OutstationOptions{CA: 1, Fields: profile.DL5104.Fields()})
	if err != nil {
		fmt.Fprintln(os.Stderr, "outstation:", err)
		return
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 4001, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 4001, Val: 1234}, Group: 9})
	_ = s.Add(station.Point{IOA: 6001, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 6001, Val: false}, Group: 1})

	if err := o.Start(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "outstation start:", err)
		return
	}
	close(ready)
	<-ctx.Done()
	_ = o.Close()
}
