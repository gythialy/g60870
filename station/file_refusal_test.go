package station

import (
	"errors"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
)

// TestDownloadFileSelectRefused asserts a refusal of the select step returns at
// the refusal frame. g60870's own outstation answers a failed read with a
// negative F_SC_NA_1, which is exactly the shape the old predicate missed.
func TestDownloadFileSelectRefused(t *testing.T) {
	m, _ := newLoopWith(t, OutstationOptions{CA: 1})
	m.opts.Timeout = 4 * time.Second

	start := time.Now()
	_, err := m.DownloadFile(t.Context(), 7)
	if !errors.Is(err, ErrFileRefused) {
		t.Fatalf("err = %v, want ErrFileRefused", err)
	}
	if !errors.Is(err, ErrFileTransfer) {
		t.Fatalf("err = %v is not also ErrFileTransfer", err)
	}
	if took := time.Since(start); took > refusalBudget {
		t.Fatalf("refusal took %v, want under %v", took, refusalBudget)
	}
}

// TestFileDirectoryRefused asserts a refused directory call returns instead of
// waiting for a termination frame that never comes.
func TestFileDirectoryRefused(t *testing.T) {
	m, _ := newLoopWith(t, OutstationOptions{CA: 1})
	m.opts.Timeout = 4 * time.Second

	start := time.Now()
	if _, err := m.FileDirectory(t.Context(), 7); !errors.Is(err, ErrFileRefused) {
		t.Fatalf("err = %v, want ErrFileRefused", err)
	}
	if took := time.Since(start); took > refusalBudget {
		t.Fatalf("refusal took %v", took)
	}
}

// TestUploadFileRefused asserts the acknowledge step reports a refusal as a
// refused transfer rather than a generic activation failure.
func TestUploadFileRefused(t *testing.T) {
	m, _ := newLoopWith(t, OutstationOptions{CA: 1})
	m.opts.Timeout = 4 * time.Second

	start := time.Now()
	err := m.UploadFile(t.Context(), 7, "a", []byte{1, 2, 3})
	if !errors.Is(err, ErrFileRefused) {
		t.Fatalf("err = %v, want ErrFileRefused", err)
	}
	if took := time.Since(start); took > refusalBudget {
		t.Fatalf("refusal took %v", took)
	}
}

// TestDownloadFileSectionRefused asserts the section request step ends on a
// negative answer too: the outstation refuses it after the select succeeded.
func TestDownloadFileSectionRefused(t *testing.T) {
	m, conn := newStartedMaster(t, MasterOptions{CA: 1, Timeout: 4 * time.Second})
	ready := &iec.ASDU{Type: iec.FSRNA1, Cause: iec.Cause{Reason: iec.COTActivationConfirm}, CA: 1,
		Objects: []iec.Object{&iec.FileSectionReady{IOA: 7, NOF: 1, NOS: 1, LOS: 3}}}
	neg := &iec.ASDU{Type: iec.FSCNA1, Cause: iec.Cause{Reason: iec.COTUnknownObjectAddress, PN: true}, CA: 1,
		Objects: []iec.Object{&iec.FileCall{IOA: 7, NOF: 1, NOS: 1, SCQ: fileRequest}}}
	go func() {
		pushOnRequest(conn, m.opts.Fields, ready)
		// waitSent only reports that some frame left, not that another one did,
		// so the second answer has to wait for the section request to be issued.
		time.Sleep(20 * time.Millisecond)
		pushNoT(conn, m.opts.Fields, neg)
	}()
	start := time.Now()
	if _, err := m.DownloadFile(t.Context(), 7); !errors.Is(err, ErrFileRefused) {
		t.Fatalf("err = %v, want ErrFileRefused", err)
	}
	if took := time.Since(start); took > refusalBudget {
		t.Fatalf("refusal took %v", took)
	}
}

// TestDownloadFileRoundTrip is the positive control: the same loopback that
// refuses above transfers the bytes once a provider is configured.
func TestDownloadFileRoundTrip(t *testing.T) {
	files := &fakeFiles{files: map[uint32][]byte{7: {9, 8, 7}}}
	m, _ := newLoopWith(t, OutstationOptions{CA: 1, Files: files})
	got, err := m.DownloadFile(t.Context(), 7)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if string(got) != string([]byte{9, 8, 7}) {
		t.Fatalf("data = %x", got)
	}
}
