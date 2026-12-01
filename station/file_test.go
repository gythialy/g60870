package station

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
)

// fakeFiles is an in-memory provider. The file name is the address, which keeps
// the tests readable: NOF 1 is "the file at IOA".
type fakeFiles struct {
	files map[uint32][]byte
	nofs  map[uint32]uint8 // what a listing reports, if the test sets it
	err   error
}

func (f *fakeFiles) List(_ context.Context, _ uint32) ([]FileEntry, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []FileEntry
	for ioa, b := range f.files {
		out = append(out, FileEntry{NOF: f.nofs[ioa], Name: "a", Size: uint32(len(b)), Modified: time.Unix(0, 0)})
	}
	return out, nil
}

func (f *fakeFiles) Read(_ context.Context, ioa uint32, _ uint8) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	return append([]byte(nil), f.files[ioa]...), nil
}

func (f *fakeFiles) Write(_ context.Context, ioa uint32, _ uint8, data []byte) error {
	f.files[ioa] = append([]byte(nil), data...)
	return nil
}

func TestFileDirectoryMaster(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	entry := &iec.ASDU{Type: iec.FDRTA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.FileDirectory{IOA: 7, NOF: 1, LOF: 10}}}
	term := &iec.ASDU{Type: iec.FLSNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
		Objects: []iec.Object{&iec.FileLastSection{IOA: 7}}}
	go pushAfterRequest(conn, m.opts.Fields, entry, term)
	got, err := m.FileDirectory(t.Context(), 7)
	if err != nil {
		t.Fatalf("directory: %v", err)
	}
	if len(got) != 1 || got[0].LOF != 10 {
		t.Fatalf("entries = %+v", got)
	}
}

func TestDownloadFileMaster(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	data := []byte{1, 2, 3}
	var sum uint8
	for _, b := range data {
		sum += b
	}
	go pushOnRequest(conn, m.opts.Fields, &iec.ASDU{Type: iec.FSRNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.FileSectionReady{IOA: 7, NOF: 1, NOS: 1, LOS: uint32(len(data))}}})
	go func() {
		time.Sleep(20 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FSGNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
			Objects: []iec.Object{&iec.FileSegment{IOA: 7, NOF: 1, NOS: 1, Data: data}}})
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FLSNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
			Objects: []iec.Object{&iec.FileLastSection{IOA: 7, NOF: 1, NOS: 1, CHS: sum}}})
	}()
	got, err := m.DownloadFile(t.Context(), 7)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("data = %x", got)
	}
}

func TestOutstationFileCallList(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{7: {1, 2, 3}}}
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileCall{IOA: 7, SCQ: fileList}}})
	if len(frames) != 2 || frames[0].ASDU.Type != iec.FDRTA1 || frames[1].ASDU.Type != iec.FLSNA1 {
		t.Fatalf("frames = %+v", frames)
	}
}

func TestOutstationFileCallRequest(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{7: {1, 2, 3}}}
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileCall{IOA: 7, NOF: 1, NOS: 1, SCQ: fileRequest}}})
	if len(frames) != 2 || frames[0].ASDU.Type != iec.FSGNA1 || frames[1].ASDU.Type != iec.FLSNA1 {
		t.Fatalf("frames = %+v", frames)
	}
}

func TestUploadFileMaster(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	go func() {
		pushAfterRequest(conn, m.opts.Fields, &iec.ASDU{Type: iec.FAFNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
			Objects: []iec.Object{&iec.FileAck{IOA: 7}}})
		time.Sleep(20 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FAFNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
			Objects: []iec.Object{&iec.FileAck{IOA: 7}}})
	}()
	if err := m.UploadFile(t.Context(), 7, []byte{1, 2, 3}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	first := conn.next(t, m.opts.Fields)
	if first.Type != iec.FFRNA1 {
		t.Fatalf("first = %s", first.Type)
	}
}

func TestDownloadFileChecksumMismatch(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	go pushOnRequest(conn, m.opts.Fields, &iec.ASDU{Type: iec.FSRNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.FileSectionReady{IOA: 7, NOF: 1, NOS: 1, LOS: 3}}})
	go func() {
		time.Sleep(20 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FSGNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
			Objects: []iec.Object{&iec.FileSegment{IOA: 7, NOF: 1, NOS: 1, Data: []byte{1, 2, 3}}}})
		pushNoT(conn, m.opts.Fields, &iec.ASDU{Type: iec.FLSNA1, Cause: iec.Cause{Reason: iec.COTActivationTerminated}, CA: 1,
			Objects: []iec.Object{&iec.FileLastSection{IOA: 7, NOF: 1, NOS: 1, CHS: 0xff}}})
	}()
	if _, err := m.DownloadFile(t.Context(), 7); err == nil {
		t.Fatal("expected a checksum error")
	}
}

func TestOutstationUploadRoundTrip(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{}}
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.FFRNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileReady{IOA: 7, NOF: 1, LOF: 3}}})
	if len(frames) != 1 || frames[0].ASDU.Type != iec.FAFNA1 {
		t.Fatalf("ready frames = %+v", frames)
	}
	if frames := o.Handle(&iec.ASDU{Type: iec.FDRTA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileDirectory{IOA: 7, Data: []byte{1, 2, 3}}}}); len(frames) != 0 {
		t.Fatalf("segment frames = %+v", frames)
	}
	frames = o.Handle(&iec.ASDU{Type: iec.FAFNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileAck{IOA: 7}}})
	if len(frames) != 1 || frames[0].ASDU.Type != iec.FAFNA1 || frames[0].ASDU.Cause.PN {
		t.Fatalf("ack frames = %+v", frames)
	}
	if !bytes.Equal(files.files[7], []byte{1, 2, 3}) {
		t.Fatalf("stored = %x", files.files[7])
	}
}

func TestOutstationFileRejects(t *testing.T) {
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1})
	if err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileCall{IOA: 7, SCQ: fileList}}})
	if len(frames) != 1 || !frames[0].ASDU.Cause.PN {
		t.Fatalf("nil provider frames = %+v", frames)
	}
	if frames := o.Handle(&iec.ASDU{Type: iec.FFRNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1}); len(frames) != 1 || !frames[0].ASDU.Cause.PN {
		t.Fatalf("bad ready frames = %+v", frames)
	}
	if frames := o.Handle(&iec.ASDU{Type: iec.FAFNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileAck{IOA: 7}}}); len(frames) != 1 || !frames[0].ASDU.Cause.PN {
		t.Fatalf("nil provider ack frames = %+v", frames)
	}
}

func TestFileDirectoryTimeout(t *testing.T) {
	m, _ := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 30 * time.Millisecond})
	if _, err := m.FileDirectory(t.Context(), 7); err == nil {
		t.Fatal("expected a timeout")
	}
}

// TestDownloadFileSelectRefusedOnAck keeps the F_AF_NA_1 refusal path working:
// a station may refuse the select on the acknowledge type instead of repeating
// the call.
func TestDownloadFileSelectRefusedOnAck(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: time.Second})
	go pushOnRequest(conn, m.opts.Fields, &iec.ASDU{Type: iec.FAFNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm, PN: true}, CA: 1,
		Objects: []iec.Object{&iec.FileAck{IOA: 7}}})
	if _, err := m.DownloadFile(t.Context(), 7); !errors.Is(err, ErrFileRefused) {
		t.Fatalf("err = %v, want ErrFileRefused", err)
	}
}

func TestOutstationFileCallSelectAndError(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{7: {1, 2, 3}}}
	o, err := NewOutstation(newFakeConn(), OutstationOptions{CA: 1, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	frames := o.Handle(&iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileCall{IOA: 7, NOF: 1, SCQ: fileSelect}}})
	if len(frames) != 1 || frames[0].ASDU.Type != iec.FSRNA1 {
		t.Fatalf("select frames = %+v", frames)
	}
	bad := &fakeFiles{err: ErrFileTransfer}
	o2, _ := NewOutstation(newFakeConn(), OutstationOptions{CA: 1, Files: bad})
	frames = o2.Handle(&iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.FileCall{IOA: 7, SCQ: fileList}}})
	if len(frames) != 1 || !frames[0].ASDU.Cause.PN {
		t.Fatalf("error frames = %+v", frames)
	}
}
