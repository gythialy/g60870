package main

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/station"
)

// TestCLIAgainstLoopbackOutstation runs the command against an in-process
// outstation on loopback: initialisation, interrogation and one command.
func TestCLIAgainstLoopbackOutstation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	addr, stop := outstation(ctx, t)
	defer stop()

	var out, errOut bytes.Buffer
	code := cli([]string{"-addr", addr, "-ca", "1", "-interrogate", "-cmd-ioa", "6001", "-on"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit %d, stderr: %s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"initialised",
		"M_SP_NA_1",
		"interrogation answered",
		"command IOA 6001 on: selected and executed",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("stdout does not contain %q:\n%s", want, text)
		}
	}
}

// TestCLIUnreachableExitsNonZero proves a failed step is an exit status, not a
// silent success.
func TestCLIUnreachableExitsNonZero(t *testing.T) {
	addr := freeAddr(t)
	var out, errOut bytes.Buffer
	if code := cli([]string{"-addr", addr, "-ca", "1"}, &out, &errOut); code == 0 {
		t.Fatalf("exit 0 for an unreachable outstation, stdout: %s", out.String())
	}
	if !strings.Contains(errOut.String(), "dial") {
		t.Errorf("stderr does not explain the failure: %s", errOut.String())
	}
}

// TestCLIRejectsBadFlags checks the usage exit status.
func TestCLIRejectsBadFlags(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := cli([]string{"-ca", "0"}, &out, &errOut); code == 0 {
		t.Fatalf("exit 0 for -ca 0, stderr: %s", errOut.String())
	}
	if code := cli([]string{"-nosuchflag"}, &out, &errOut); code == 0 {
		t.Fatalf("exit 0 for an unknown flag")
	}
}

// outstation starts a 104 outstation on loopback and returns its address.
func outstation(ctx context.Context, t *testing.T) (string, func()) {
	t.Helper()
	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go serve(ctx, c)
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	return ln.Addr().String(), func() { _ = ln.Close() }
}

// serve runs one controlled station until ctx is cancelled.
func serve(ctx context.Context, c *apci.Conn) {
	defer func() { _ = c.Close() }()

	o, err := station.NewOutstation(c, station.OutstationOptions{CA: 1, Fields: iec.IEC104Fields()})
	if err != nil {
		return
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 4001, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 4001, Val: 1234}, Group: 9})
	_ = s.Add(station.Point{IOA: 6001, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 6001}, Group: 1})

	if err := o.Start(ctx); err != nil {
		return
	}
	<-ctx.Done()
	_ = o.Close()
}

// freeAddr returns a loopback address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return addr
}
