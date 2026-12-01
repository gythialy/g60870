// Command 104-tls runs an IEC 60870-5-104 outstation and a master over TLS,
// with a throwaway certificate generated in this process. Nothing is written to
// disk: the certificate is an ECDSA P-256 key and a self-signed leaf for
// 127.0.0.1, and the master trusts it through an in-memory pool.
//
//	go run ./examples/104-tls
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/profile"
	"github.com/gythialy/go60870/station"
)

func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "104-tls:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	cert, pool, err := selfSigned()
	if err != nil {
		return fmt.Errorf("certificate: %w", err)
	}
	say(out, "step 1/5 throwaway ECDSA P-256 certificate for 127.0.0.1 generated in process\n")

	serverOpts := apci.Options{TLS: &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}}
	clientOpts := apci.Options{TLS: &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS12,
	}}

	ready := make(chan struct{})
	ln, err := apci.Listen(ctx, "127.0.0.1:0", serverOpts, func(c *apci.Conn) {
		go serve(ctx, c, ready)
	})
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() { _ = ln.Close() }()
	say(out, "step 2/5 tls outstation listening on %s\n", ln.Addr())

	conn, err := apci.Dial(ctx, ln.Addr().String(), clientOpts)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}

	m, err := station.NewMaster(conn, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5104.Fields(),
		Protocol: station.Proto104,
	})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = m.Close() }()

	select {
	case <-ready:
	case <-ctx.Done():
		return errors.New("tls outstation did not become ready")
	}

	if err := m.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	// Dial only returns once the client has verified the server against the
	// pool built from the certificate generated above, so reaching this line
	// means the handshake really happened.
	say(out, "step 3/5 tls handshake verified by the client, STARTDT completed\n")

	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation: %w", err)
	}
	say(out, "step 4/5 station interrogation answered over tls\n")

	cmd := &iec.SingleCommand{IOA: 6001, On: true}
	if err := m.Select(ctx, cmd); err != nil {
		return fmt.Errorf("select: %w", err)
	}
	if err := m.Execute(ctx, cmd); err != nil {
		return fmt.Errorf("execute: %w", err)
	}
	say(out, "step 5/5 select and execute accepted; point 6001 is now on\n")
	return nil
}

// say writes one progress line. A diagnostic writer that fails mid-run is not
// worth aborting the scenario for.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// serve runs the outstation on one accepted session until the context ends.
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

// selfSigned returns a certificate for 127.0.0.1 and a pool that trusts it.
// The key lives in memory only, which is what makes the example runnable
// anywhere without setup.
func selfSigned() (tls.Certificate, *x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("generate key: %w", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "104-tls.example"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("create certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("parse certificate: %w", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool, nil
}
