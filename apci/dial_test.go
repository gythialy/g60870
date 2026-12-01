package apci

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/gythialy/go60870/link"
)

// loopbackOptions uses the system clock with generous timers: the loopback test
// proves the transport path, not the timing behaviour.
func loopbackOptions() Options {
	return Options{
		K:      12,
		W:      8,
		T1:     5 * time.Second,
		T2:     3 * time.Second,
		T3:     10 * time.Second,
		Strict: true,
	}
}

// exchange runs STARTDT from the client and one ASDU in each direction.
func exchange(t *testing.T, client, server *Conn) {
	t.Helper()
	ctx := context.Background()
	if err := client.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitEvent(t, server.Recv(), link.EventTransferStarted)

	if err := client.Send(ctx, interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("client send: %v", err)
	}
	if ev := waitEvent(t, server.Recv(), link.EventData); !bytes.Equal(ev.PDU, interrogationASDU) {
		t.Fatalf("server received % x", ev.PDU)
	}
	if err := server.Send(ctx, interrogationASDU, link.SendOptions{}); err != nil {
		t.Fatalf("server send: %v", err)
	}
	if ev := waitEvent(t, client.Recv(), link.EventData); !bytes.Equal(ev.PDU, interrogationASDU) {
		t.Fatalf("client received % x", ev.PDU)
	}
	if got := client.State(); got != link.StateTransfer {
		t.Fatalf("client state %v", got)
	}
	if got := server.State(); got != link.StateTransfer {
		t.Fatalf("server state %v", got)
	}
}

func TestDialAndListen(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	accepted := make(chan *Conn, 1)
	opts := loopbackOptions()
	l, err := Listen(ctx, "127.0.0.1:0", opts, func(c *Conn) { accepted <- c })
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	client, err := Dial(ctx, l.Addr().String(), opts)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	var server *Conn
	select {
	case server = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("no accepted session")
	}

	exchange(t, client, server)

	_ = client.Close()
	_ = server.Close()
	if err := l.Close(); err != nil {
		t.Fatalf("listener close: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("second listener close: %v", err)
	}
	checkGoroutines(t, before)
}

func TestDialAndListenTLS(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cert, pool := selfSigned(t)
	opts := loopbackOptions()
	serverOpts := opts
	serverOpts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	clientOpts := opts
	clientOpts.TLS = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}

	accepted := make(chan *Conn, 1)
	l, err := Listen(ctx, "127.0.0.1:0", serverOpts, func(c *Conn) { accepted <- c })
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	client, err := Dial(ctx, l.Addr().String(), clientOpts)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	var server *Conn
	select {
	case server = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("no accepted session")
	}

	exchange(t, client, server)

	_ = client.Close()
	_ = server.Close()
	_ = l.Close()
	checkGoroutines(t, before)
}

func TestDialRefused(t *testing.T) {
	// Reserve a port, close it, and dial it: the connection must fail.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	if _, err := Dial(context.Background(), addr, loopbackOptions()); err == nil {
		t.Fatal("dial to a closed port succeeded")
	}
}

func TestListenRequiresCallback(t *testing.T) {
	if _, err := Listen(context.Background(), "127.0.0.1:0", loopbackOptions(), nil); err == nil {
		t.Fatal("listen without a callback succeeded")
	}
}

// selfSigned returns a certificate for 127.0.0.1 and a pool that trusts it.
func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "apci.test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool
}

func TestListenStopsOnContextCancel(t *testing.T) {
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	l, err := Listen(ctx, "127.0.0.1:0", loopbackOptions(), func(*Conn) {})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	cancel()
	if err := l.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	checkGoroutines(t, before)
}
