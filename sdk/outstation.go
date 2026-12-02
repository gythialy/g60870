package sdk

import (
	"context"
	"log/slog"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/station"
)

// OutstationOptions configures an outstation.
type OutstationOptions struct {
	CA            uint16
	Fields        iec.FieldLengths
	Encode        iec.EncodeOptions
	Profile       profile.Profile
	QueueSize     int
	FeedSize      int
	SendTimeout   time.Duration
	LinkAddr      uint16
	Interrogation station.InterrogationOptions
	Command       station.CommandOptions
	Clock         station.ClockOptions
	OnASDU        func(*iec.ASDU)

	Logger *slog.Logger
	Points []station.Point
}

// Outstation is a Tier 1 outstation: it embeds the station outstation.
type Outstation struct {
	*station.Outstation
}

// NewOutstation wires a controlled station to l.
func NewOutstation(l link.Conn, opts OutstationOptions) (*Outstation, error) {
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
	st, err := station.NewOutstation(l, station.OutstationOptions{
		CA:            opts.CA,
		Fields:        opts.Fields,
		Encode:        opts.Encode,
		Profile:       opts.Profile,
		QueueSize:     opts.QueueSize,
		FeedSize:      opts.FeedSize,
		SendTimeout:   opts.SendTimeout,
		LinkAddr:      opts.LinkAddr,
		Interrogation: opts.Interrogation,
		Command:       opts.Command,
		Clock:         opts.Clock,
		OnASDU:        opts.OnASDU,
	})
	if err != nil {
		return nil, err
	}
	for _, p := range opts.Points {
		_ = st.Store().Add(p)
	}
	return &Outstation{Outstation: st}, nil
}

// Run blocks until ctx is cancelled, draining events and changes.
func (o *Outstation) Run(ctx context.Context) error {
	if o.Outstation == nil {
		return nil
	}
	return o.Outstation.Run(ctx)
}

// Stop releases resources.
func (o *Outstation) Stop(ctx context.Context) error {
	_ = ctx
	return o.Close()
}
