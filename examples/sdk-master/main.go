// Command sdk-master demonstrates the Tier 1 sdk over an in-process net.Pipe.
//
//	go run ./examples/sdk-master
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/sdk"
	"github.com/gythialy/g60870/station"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "sdk-master:", err)
		os.Exit(1)
	}
}

func run(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	a, b := net.Pipe()
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()

	opts := apci.Options{}

	oc, err := apci.NewConn(b, opts)
	if err != nil {
		return fmt.Errorf("outstation conn: %w", err)
	}
	o, err := sdk.NewOutstation(oc, sdk.OutstationOptions{
		CA:     1,
		Fields: profile.DL5104.Fields(),
		Points: []station.Point{
			{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1},
		},
	})
	if err != nil {
		return fmt.Errorf("outstation: %w", err)
	}
	defer func() { _ = o.Stop(ctx) }()
	go func() { _ = o.Run(ctx) }()

	mc, err := apci.NewConn(a, opts)
	if err != nil {
		return fmt.Errorf("master conn: %w", err)
	}
	m, err := sdk.NewMaster(ctx, "", sdk.MasterOptions{
		CA:       1,
		Fields:   profile.DL5104.Fields(),
		Protocol: station.Proto104,
		Conn:     mc,
	})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = m.Stop(ctx) }()

	if err := m.Start(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogate: %w", err)
	}
	fmt.Println("sdk-master: ok")
	return nil
}
