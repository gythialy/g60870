// Package sdk provides Tier 1 constructors that compose the lower-level packages
// into ready-to-use masters and outstations.
package sdk

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/capture"
	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/redundancy"
	"github.com/gythialy/g60870/station"
)

// MasterOptions configures a master.
type MasterOptions struct {
	CA            uint16
	Fields        iec.FieldLengths
	Encode        iec.EncodeOptions
	Profile       profile.Profile
	Protocol      station.Protocol
	Timeout       time.Duration
	QOI           uint8
	SkipClockSync bool
	OnASDU        func(*iec.ASDU)
	InitSteps     []station.InitStep

	Logger     *slog.Logger
	Recorder   *capture.Recorder
	Redundancy *RedundancyOptions
	Supervisor *station.SupervisorOptions
	Clock      apci.Clock

	Dialer func(context.Context, string, apci.Options) (*apci.Conn, error)
	Conn   link.Conn
}

// RedundancyOptions configures a two-plane master.
type RedundancyOptions struct {
	SecondaryAddr string
	Policy        redundancy.Policy
	Warm          bool
	Initialise    func(context.Context, link.Conn) error
}

// Master is a Tier 1 master: it embeds the station master and its link.
type Master struct {
	*station.Master

	conn       link.Conn
	recorder   *capture.Recorder
	supervisor *station.Supervisor
}

// NewMaster dials (or reuses) a link and wires a station master on top of it.
func NewMaster(ctx context.Context, addr string, opts MasterOptions) (*Master, error) {
	if opts.Profile == (profile.Profile{}) {
		opts.Profile = profile.IEC104
	}
	if err := opts.Profile.Validate(); err != nil {
		return nil, err
	}
	if opts.Fields == (iec.FieldLengths{}) {
		opts.Fields = opts.Profile.Fields()
	} else {
		if err := opts.Fields.Validate(); err != nil {
			return nil, err
		}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.QOI == 0 {
		opts.QOI = station.QOIStation
	}

	dialer := opts.Dialer
	if dialer == nil {
		dialer = func(ctx context.Context, addr string, o apci.Options) (*apci.Conn, error) {
			return apci.Dial(ctx, addr, o)
		}
	}

	apciOpts := apci.Options{
		Fields:   opts.Fields,
		Profile:  opts.Profile,
		Clock:    opts.Clock,
		Logger:   opts.Logger,
		Recorder: opts.Recorder,
	}
	if opts.Profile.K != 0 {
		apciOpts.K = opts.Profile.K
	}
	if opts.Profile.W != 0 {
		apciOpts.W = opts.Profile.W
	}
	if opts.Profile.T1 != 0 {
		apciOpts.T1 = opts.Profile.T1
	}
	if opts.Profile.T2 != 0 {
		apciOpts.T2 = opts.Profile.T2
	}
	if opts.Profile.T3 != 0 {
		apciOpts.T3 = opts.Profile.T3
	}

	conn := opts.Conn
	if conn == nil {
		c, err := dialer(ctx, addr, apciOpts)
		if err != nil {
			return nil, err
		}
		conn = c
	}

	if opts.Redundancy != nil {
		secAddr := opts.Redundancy.SecondaryAddr
		secConn, err := dialer(ctx, secAddr, apciOpts)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		policy := opts.Redundancy.Policy
		if opts.Redundancy.Warm {
			policy.Mode = redundancy.StandbyWarm
		}
		if opts.Redundancy.Initialise != nil {
			policy.Initialise = opts.Redundancy.Initialise
		}
		conn = redundancy.Wrap(conn, secConn, policy)
		if conn == nil {
			return nil, fmt.Errorf("sdk: redundancy wrap failed")
		}
	}

	st, err := station.NewMaster(conn, station.MasterOptions{
		CA:            opts.CA,
		Fields:        opts.Fields,
		Encode:        opts.Encode,
		Profile:       opts.Profile,
		Protocol:      opts.Protocol,
		Timeout:       opts.Timeout,
		QOI:           opts.QOI,
		SkipClockSync: opts.SkipClockSync,
		OnASDU:        opts.OnASDU,
		InitSteps:     opts.InitSteps,
	})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	var sup *station.Supervisor
	if opts.Supervisor != nil {
		so := *opts.Supervisor
		s, err := station.NewSupervisor(so)
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		sup = s
	}

	return &Master{
		Master:     st,
		conn:       conn,
		recorder:   opts.Recorder,
		supervisor: sup,
	}, nil
}

// Start runs the initialisation sequence (STARTDT, interrogation, clock sync).
func (m *Master) Start(ctx context.Context) error {
	if m.Master == nil {
		return nil
	}
	return m.Master.Start(ctx)
}

// Conn returns the underlying link.
func (m *Master) Conn() link.Conn { return m.conn }

// Station returns the embedded station master.
func (m *Master) Station() *station.Master { return m.Master }

// Stop releases resources.
func (m *Master) Stop(ctx context.Context) error {
	_ = ctx
	if m.supervisor != nil {
		m.supervisor.Stop()
	}
	if m.recorder != nil {
		_ = m.recorder.Close()
	}
	return m.Close()
}
