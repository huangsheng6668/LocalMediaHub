package ble

import (
	"context"
	"testing"

	"tinygo.org/x/bluetooth"
)

// recordingRecorder is a test double for connectRecorder. It captures every
// RecordConnect outcome so the test can assert connectLocked wired the recorder
// in with the right ok/fail polarity.
type recordingRecorder struct {
	records []bool
}

func (r *recordingRecorder) RecordConnect(ok bool) { r.records = append(r.records, ok) }

// TestNewCentralScannerDoesNotPanic lives in central_test.go and runs against
// the real tinygo path (adapter.Enable fails gracefully on hosts without a
// usable radio). It is intentionally NOT duplicated in this file;
// central_adapter_test.go is the adapter companion that exercises
// the recorder seam only.

// An invalid MAC reaches connectLocked's deferred recorder without touching
// a real adapter. A syntactically valid "fake" MAC still requires a radio.
func TestConnectLocked_RecordsOutcomeOnRecorder(t *testing.T) {
	rec := &recordingRecorder{}
	s := &tinyGoCentralScanner{recorder: rec}
	if err := s.Connect(context.Background(), "invalid-mac"); err != bluetooth.ErrInvalidMAC {
		t.Fatalf("expected invalid MAC error, got %v", err)
	}
	if len(rec.records) != 1 {
		t.Fatalf("expected exactly one RecordConnect call, got %d (records=%v)", len(rec.records), rec.records)
	}
	if rec.records[0] {
		t.Fatal("expected the recorded outcome to be a failure")
	}
}

func TestConnectLocked_NilRecorderDoesNotPanic(t *testing.T) {
	s := &tinyGoCentralScanner{}
	if err := s.Connect(context.Background(), "invalid-mac"); err != bluetooth.ErrInvalidMAC {
		t.Fatalf("expected invalid MAC error with nil recorder, got %v", err)
	}
}
