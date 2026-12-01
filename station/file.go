package station

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/gythialy/g60870/iec"
)

// File transfer errors.
var (
	// ErrNoFiles reports that no FileProvider is configured.
	ErrNoFiles = errors.New("station: no file provider")
	// ErrFileChecksum reports a section checksum mismatch.
	ErrFileChecksum = errors.New("station: file checksum mismatch")
	// ErrFileTransfer reports a file transfer that did not complete.
	ErrFileTransfer = errors.New("station: file transfer failed")
	// ErrFileRefused reports a file step the far side answered negatively.
	ErrFileRefused = errors.New("station: file transfer refused")
	// ErrFileGap reports a transfer that lost bytes: the section announced a
	// length the segments never delivered, which is what a full queue at the far
	// side looks like from here.
	ErrFileGap = errors.New("station: file transfer lost a segment")
)

// FileEntry is one directory entry. NOF is the file name as it travels on the
// wire — the file types carry a number, not a string — and Name is the label the
// application keeps for it; a provider that sets only Name still lists, but a
// master can then only address the entry through NOF 0, which means "the file at
// that address".
type FileEntry struct {
	NOF      uint8
	Name     string
	Size     uint32
	Modified time.Time
}

// FileProvider is the application side of file transfer 120-127. A provider
// that returns an error is answered negatively; a nil provider answers NO_DATA.
type FileProvider interface {
	// List returns the files available at ioa.
	List(ctx context.Context, ioa uint32) ([]FileEntry, error)
	// Read returns the file named nof at ioa. NOF 0 is the file that address
	// holds when the master did not name one.
	Read(ctx context.Context, ioa uint32, nof uint8) ([]byte, error)
	// Write stores a file the master uploaded under the name nof.
	Write(ctx context.Context, ioa uint32, nof uint8, data []byte) error
}

// File call qualifiers.
const (
	fileSelect         uint8 = 1
	fileRequest        uint8 = 2
	fileRequestSection uint8 = 3
	fileList           uint8 = 4
)

// FileDirectory reads the directory at ioa. An empty directory is reported as
// an empty slice, not an error.
func (m *Master) FileDirectory(ctx context.Context, ioa uint32) ([]iec.FileDirectory, error) {
	req := &iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
		Objects: []iec.Object{&iec.FileCall{IOA: ioa, SCQ: fileList}}}
	answers, err := m.collectFile(ctx, req, func(a *iec.ASDU) bool {
		switch a.Type {
		case iec.FDRTA1, iec.FSCNA1, iec.FLSNA1, iec.FAFNA1:
			return true
		}
		return false
	}, func(a *iec.ASDU) bool {
		return a.Type == iec.FLSNA1
	})
	if err != nil {
		return nil, err
	}
	if neg := refusedFile(answers); neg != nil {
		return nil, fileRefusal(neg)
	}
	var out []iec.FileDirectory
	for _, a := range answers {
		for _, o := range a.Objects {
			if d, ok := o.(*iec.FileDirectory); ok {
				out = append(out, *d)
			}
		}
	}
	return out, nil
}

// DownloadFile reads one file. The section checksum is verified; a mismatch is
// ErrFileChecksum and no partial file is returned. It keeps the whole file in
// memory; use DownloadFileTo to stream one to a writer instead.
func (m *Master) DownloadFile(ctx context.Context, ioa uint32) ([]byte, error) {
	var buf bytes.Buffer
	if err := m.DownloadFileTo(ctx, ioa, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DownloadFileTo streams one file into w. Each segment is handed over as it
// arrives, so the transfer holds one segment and not the file, and the section
// checksum is accumulated on the way. A section shorter than the length the far
// side announced is ErrFileGap, which is what a lost frame looks like here.
func (m *Master) DownloadFileTo(ctx context.Context, ioa uint32, w io.Writer) error {
	if w == nil {
		return fmt.Errorf("%w: nil writer", ErrFileTransfer)
	}
	sel := &iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
		Objects: []iec.Object{&iec.FileCall{IOA: ioa, SCQ: fileSelect}}}
	answers, err := m.collectFile(ctx, sel, func(a *iec.ASDU) bool {
		// A refusal repeats the call type (F_SC_NA_1) with P/N set, and some
		// stations refuse on F_AF_NA_1 instead; both have to be watched for.
		switch a.Type {
		case iec.FSRNA1, iec.FAFNA1, iec.FSCNA1:
			return true
		}
		return false
	}, func(*iec.ASDU) bool { return true })
	if err != nil {
		return err
	}
	if neg := refusedFile(answers); neg != nil {
		return fileRefusal(neg)
	}
	var ready *iec.FileSectionReady
	for _, a := range answers {
		for _, o := range a.Objects {
			if s, ok := o.(*iec.FileSectionReady); ok {
				ready = s
			}
		}
	}
	if ready == nil {
		return fmt.Errorf("%w: no section ready", ErrFileTransfer)
	}

	call := &iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
		Objects: []iec.Object{&iec.FileCall{IOA: ioa, NOF: ready.NOF, NOS: ready.NOS, SCQ: fileRequest}}}
	var (
		sum      uint8
		received uint32
		last     *iec.FileLastSection
	)
	err = m.collectFileStream(ctx, call, func(a *iec.ASDU) bool {
		switch a.Type {
		case iec.FSGNA1, iec.FLSNA1, iec.FAFNA1, iec.FSCNA1:
			return true
		}
		return false
	}, func(a *iec.ASDU) bool { return a.Type == iec.FLSNA1 }, func(a *iec.ASDU) error {
		if a.Cause.PN {
			return fileRefusal(a)
		}
		for _, o := range a.Objects {
			switch x := o.(type) {
			case *iec.FileSegment:
				received += uint32(len(x.Data))
				for _, b := range x.Data {
					sum += b
				}
				if _, err := w.Write(x.Data); err != nil {
					return err
				}
			case *iec.FileLastSection:
				last = x
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if last == nil {
		return fmt.Errorf("%w: no last section", ErrFileTransfer)
	}
	// The announced length is the only count on the wire, so it is what names a
	// transfer that lost frames; a checksum mismatch is the weaker signal.
	if ready.LOS != 0 && received != ready.LOS {
		return fmt.Errorf("%w: %d of %d octets", ErrFileGap, received, ready.LOS)
	}
	if last.CHS != 0 && sum != last.CHS {
		return fmt.Errorf("%w: %#02x, want %#02x", ErrFileChecksum, sum, last.CHS)
	}
	return nil
}

// UploadFile sends one file as ready + directory segments + acknowledgement.
func (m *Master) UploadFile(ctx context.Context, ioa uint32, data []byte) error {
	return m.UploadFileFrom(ctx, ioa, uint32(len(data)), bytes.NewReader(data), nil)
}

// UploadFileFrom sends a file of size octets read from r, one segment at a time:
// the caller never holds the file. progress, if set, sees the running byte count
// after each segment left.
func (m *Master) UploadFileFrom(ctx context.Context, ioa uint32, size uint32, r io.Reader, progress func(sent int)) error {
	if r == nil {
		return fmt.Errorf("%w: nil reader", ErrFileTransfer)
	}
	ready := &iec.ASDU{Type: iec.FFRNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
		Objects: []iec.Object{&iec.FileReady{IOA: ioa, NOF: 1, LOF: size, FRQ: 1}}}
	if err := m.fileActivation(ctx, ready); err != nil {
		return err
	}
	buf := make([]byte, fileSegment)
	sent := 0
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			seg := &iec.ASDU{Type: iec.FDRTA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
				Objects: []iec.Object{&iec.FileDirectory{IOA: ioa, NOF: 1, LOF: size, FRQ: 1, Data: buf[:n]}}}
			if err := m.Send(ctx, seg); err != nil {
				return err
			}
			sent += n
			if progress != nil {
				progress(sent)
			}
		}
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			// A short final read is the normal end of a stream.
		case err != nil:
			return fmt.Errorf("%w: read: %w", ErrFileTransfer, err)
		}
		if err != nil {
			break
		}
	}
	ack := &iec.ASDU{Type: iec.FAFNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: m.opts.CA,
		Objects: []iec.Object{&iec.FileAck{IOA: ioa, NOF: 1, AFQ: 0}}}
	return m.fileActivation(ctx, ack)
}

// fileActivation sends one activation of a file transfer and keeps the file
// error class: a refusal there is a refused transfer, not a generic refusal.
func (m *Master) fileActivation(ctx context.Context, req *iec.ASDU) error {
	err := m.activation(ctx, req)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrRefused):
		return fmt.Errorf("%w: %w: %w", ErrFileTransfer, ErrFileRefused, err)
	}
	return fmt.Errorf("%w: %w", ErrFileTransfer, err)
}

// fileSegment is the payload one segment carries. It is what this implementation
// puts on the wire and what a small link can hold; the standard leaves the size
// to the profile.
const fileSegment = 200

// refusedFile returns the first negative answer of a file step, or nil.
func refusedFile(answers []*iec.ASDU) *iec.ASDU {
	for _, a := range answers {
		if a.Cause.PN {
			return a
		}
	}
	return nil
}

// fileRefusal reports a negative file answer as both ErrFileTransfer and
// ErrFileRefused, naming the cause.
func fileRefusal(a *iec.ASDU) error {
	return fmt.Errorf("%w: %w: %s", ErrFileTransfer, ErrFileRefused, a.Cause)
}

// collectFile sends req and collects answers until done. It is the multi-frame
// form of Exchange for the file types. A negative answer always ends the
// collection: a refusal travels as the negative form of whichever call was
// sent, so waiting for the positive terminal frame would only burn the deadline.
func (m *Master) collectFile(ctx context.Context, req *iec.ASDU, filter, done func(*iec.ASDU) bool) ([]*iec.ASDU, error) {
	if err := m.ready(req); err != nil {
		return nil, err
	}
	w := m.expectAll(filter, func(a *iec.ASDU) (bool, error) { return a.Cause.PN || done(a), nil })
	defer m.forget(w)
	if err := m.request(ctx, req); err != nil {
		return nil, err
	}
	if err := w.wait(ctx, m.opts.timeout()); err != nil {
		return nil, err
	}
	return w.all, nil
}

// collectFileStream is collectFile for an answer whose frames carry the payload:
// each matching ASDU goes to each as it arrives and nothing is accumulated. An
// error from each ends the collection and is returned.
func (m *Master) collectFileStream(ctx context.Context, req *iec.ASDU, filter, done func(*iec.ASDU) bool, each func(*iec.ASDU) error) error {
	if err := m.ready(req); err != nil {
		return err
	}
	var streamErr error
	w := m.expectStream(filter, func(a *iec.ASDU) (bool, error) {
		if err := each(a); err != nil {
			streamErr = err
			return true, nil
		}
		return a.Cause.PN || done(a), nil
	})
	defer m.forget(w)
	if err := m.request(ctx, req); err != nil {
		return err
	}
	if err := w.wait(ctx, m.opts.timeout()); err != nil {
		return err
	}
	if streamErr != nil {
		return streamErr
	}
	if w.seen == 0 {
		return ErrNoAnswer
	}
	return nil
}

// answerFileCall serves F_SC_NA_1: directory, select or section request.
func (o *Outstation) answerFileCall(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FSCNA1, nil, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	call, ok := a.Objects[0].(*iec.FileCall)
	if !ok {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FSCNA1, a.Objects[0], iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	if o.opts.Files == nil {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FSCNA1, call, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	ctx := context.Background()
	switch call.SCQ {
	case fileList:
		entries, err := o.opts.Files.List(ctx, call.IOA)
		if err != nil {
			return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FSCNA1, call, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
		}
		frames := make([]Frame, 0, len(entries)+1)
		for _, e := range entries {
			// The name on the wire is the number the provider gave the entry; the
			// listing does not invent one, so a master can address it back.
			frames = append(frames, Frame{ASDU: &iec.ASDU{Type: iec.FDRTA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: o.opts.CA,
				Objects: []iec.Object{&iec.FileDirectory{IOA: call.IOA, NOF: e.NOF, LOF: e.Size, FRQ: 0}}}, Prio: PrioInterrogation})
		}
		frames = append(frames, Frame{ASDU: &iec.ASDU{Type: iec.FLSNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: o.opts.CA,
			Objects: []iec.Object{&iec.FileLastSection{IOA: call.IOA, LSQ: 0}}}, Prio: PrioInterrogation})
		return frames
	case fileSelect:
		data, err := o.opts.Files.Read(ctx, call.IOA, call.NOF)
		if err != nil {
			return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FSCNA1, call, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
		}
		return []Frame{{ASDU: &iec.ASDU{Type: iec.FSRNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: o.opts.CA,
			Objects: []iec.Object{&iec.FileSectionReady{IOA: call.IOA, NOF: call.NOF, NOS: 1, LOS: uint32(len(data)), SRQ: 1}}}, Prio: PrioInterrogation}}
	case fileRequest, fileRequestSection:
		data, err := o.opts.Files.Read(ctx, call.IOA, call.NOF)
		if err != nil {
			return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FSCNA1, call, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
		}
		var frames []Frame
		for off := 0; off < len(data); off += fileSegment {
			end := min(off+fileSegment, len(data))
			frames = append(frames, Frame{ASDU: &iec.ASDU{Type: iec.FSGNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: o.opts.CA,
				Objects: []iec.Object{&iec.FileSegment{IOA: call.IOA, NOF: call.NOF, NOS: call.NOS, LOS: uint32(len(data)), Data: data[off:end]}}}, Prio: PrioInterrogation})
		}
		var sum uint8
		for _, b := range data {
			sum += b
		}
		frames = append(frames, Frame{ASDU: &iec.ASDU{Type: iec.FLSNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: o.opts.CA,
			Objects: []iec.Object{&iec.FileLastSection{IOA: call.IOA, NOF: call.NOF, NOS: call.NOS, LSQ: 1, CHS: sum}}}, Prio: PrioInterrogation})
		return frames
	}
	return nil
}

func (o *Outstation) beginUpload(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return o.rejectFile(a)
	}
	ready, ok := a.Objects[0].(*iec.FileReady)
	if !ok {
		return o.rejectFile(a)
	}
	o.fileMu.Lock()
	o.uploadIOA, o.uploadNOF, o.uploadData = ready.IOA, ready.NOF, o.uploadData[:0]
	o.fileMu.Unlock()
	return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FAFNA1, &iec.FileAck{IOA: ready.IOA, NOF: ready.NOF}, iec.COTActivationConfirm, false), Prio: PrioInterrogation}}
}

func (o *Outstation) appendUpload(a *iec.ASDU) []Frame {
	o.fileMu.Lock()
	defer o.fileMu.Unlock()
	for _, obj := range a.Objects {
		if d, ok := obj.(*iec.FileDirectory); ok {
			o.uploadData = append(o.uploadData, d.Data...)
		}
	}
	return nil
}

func (o *Outstation) finishUpload(a *iec.ASDU) []Frame {
	o.fileMu.Lock()
	ioA, nof, data := o.uploadIOA, o.uploadNOF, o.uploadData
	o.uploadData = nil
	o.fileMu.Unlock()
	if o.opts.Files == nil {
		return o.rejectFile(a)
	}
	if err := o.opts.Files.Write(context.Background(), ioA, nof, data); err != nil {
		return o.rejectFile(a)
	}
	return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.FAFNA1, a.Objects[0], iec.COTActivationConfirm, false), Prio: PrioInterrogation}}
}

func (o *Outstation) rejectFile(a *iec.ASDU) []Frame {
	var obj iec.Object
	if len(a.Objects) == 1 {
		obj = a.Objects[0]
	}
	return []Frame{{ASDU: confirmASDU(o.opts.CA, a.Type, obj, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
}
