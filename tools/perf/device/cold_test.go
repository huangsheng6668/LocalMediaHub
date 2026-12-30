package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// Replay just the cold bytes through the same paced HTTP handler as the phone.
// Packet offsets are specific to the original 84 s single-track fixture. These
// timings exclude Media3, the decoder, display, and cancellations on the phone.
func TestColdSeekDelivery(t *testing.T) {
	path := os.Getenv("LMH_SEEK_VIDEO")
	if path == "" {
		t.Skip("set LMH_SEEK_VIDEO to the 84 s device fixture for the paced replay")
	}
	video, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(video)) != "4b50c79b4c1821250b205aa62bfbcc4e57e050d6d08229934551ca8f0b26f1c1" {
		t.Fatal("packet offsets need the original R6 device fixture")
	}
	// First full packet at or beyond target PTS, then target + 250 ms.
	// In particular, a first packet does not imply a rendered frame.
	for _, sample := range []struct{ start, first, buffered int }{
		{8451055, 342748, 383610},
		{8451055, 342748, 402027},
		{12056693, 138031, 176735},
	} {
		for trial := 1; trial <= 3; trial++ {
			server := httptest.NewServer(&link{path: path})
			req, err := http.NewRequest(http.MethodGet, server.URL+target, nil)
			if err != nil {
				server.Close()
				t.Fatal(err)
			}
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", sample.start))
			buf := make([]byte, sample.buffered)
			start := time.Now()
			resp, err := server.Client().Do(req)
			if err != nil {
				server.Close()
				t.Fatal(err)
			}
			_, e1 := io.ReadFull(resp.Body, buf[:sample.first])
			first := time.Since(start)
			_, e2 := io.ReadFull(resp.Body, buf[sample.first:])
			buffered := time.Since(start)
			resp.Body.Close()
			server.Close()
			if resp.StatusCode != 206 || e1 != nil || e2 != nil ||
				!bytes.Equal(buf, video[sample.start:sample.start+sample.buffered]) {
				t.Fatalf("invalid cold Range %d, HTTP %d, %v, %v", sample.start, resp.StatusCode, e1, e2)
			}
			t.Logf("start=%d toBytes=%d trial=%d targetUs=%d bufferUs=%d",
				sample.start, sample.buffered, trial, first.Microseconds(), buffered.Microseconds())
		}
	}
}
