package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"sinta-scraper/internal/stopflag"
)

// TestRunEndStatus — penanda run_state akhir (Tahap 2a/2e): stage error
// (failed) > stop user (stopped) > halaman gagal (failed) > tuntas (done).
func TestRunEndStatus(t *testing.T) {
	boom := errors.New("db meledak")
	cases := []struct {
		name        string
		err         error
		stopped     bool
		pagesFailed int
		wantStatus  string
	}{
		{"tuntas", nil, false, 0, "done"},
		{"stop user", nil, true, 0, "stopped"},
		{"stage error", boom, false, 0, "failed"},
		{"stage error + stop", boom, true, 0, "failed"},
		{"halaman gagal", nil, false, 3, "failed"},
		{"halaman gagal + stop", nil, true, 3, "stopped"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, detail := runEndStatus(c.err, c.stopped, c.pagesFailed)
			if status != c.wantStatus {
				t.Errorf("status = %q, want %q (detail %q)", status, c.wantStatus, detail)
			}
			switch {
			case c.err != nil && detail != c.err.Error():
				t.Errorf("detail = %q, mau pesan error", detail)
			case c.wantStatus == "done" && detail != "":
				t.Errorf("detail done = %q, mau kosong", detail)
			case c.wantStatus == "stopped" && !strings.Contains(detail, "user"):
				t.Errorf("detail stopped = %q, mau menyebut permintaan user", detail)
			}
		})
	}
}

// TestExitCodeRun — urutan exit code jujur (Tahap 2e): stageErr → 1 ·
// stop → 130 · halaman gagal → 1 · tuntas → 0.
func TestExitCodeRun(t *testing.T) {
	boom := errors.New("x")
	cases := []struct {
		name        string
		err         error
		stopped     bool
		pagesFailed int
		want        int
	}{
		{"tuntas", nil, false, 0, 0},
		{"stage error", boom, false, 0, 1},
		{"stage error + stop", boom, true, 0, 1},
		{"stop", nil, true, 0, 130},
		{"stop + halaman gagal", nil, true, 3, 130},
		{"halaman gagal", nil, false, 3, 1},
	}
	for _, c := range cases {
		if got := exitCodeRun(c.err, c.stopped, c.pagesFailed); got != c.want {
			t.Errorf("%s: exit = %d, want %d", c.name, got, c.want)
		}
	}
}

// TestWatchStopSignals — sinyal ke-1 → stopflag graceful + hint (TANPA
// exit); sinyal ke-2 → forceExit(130). Pengiriman sinyal OS = stdlib
// os/signal (dipercaya); logika loop & urutan diuji di sini (Tahap 2e).
func TestWatchStopSignals(t *testing.T) {
	stopflag.Reset()
	defer stopflag.Reset()

	ch := make(chan os.Signal, 2)
	logs := make(chan string, 8)
	exits := make(chan int, 1)
	go watchStopSignals(ch, func(format string, args ...any) {
		logs <- fmt.Sprintf(format, args...)
	}, func(code int) { exits <- code })

	// Sinyal ke-1: graceful — stopflag terisi + hint, TANPA exit.
	ch <- os.Interrupt
	select {
	case code := <-exits:
		t.Fatalf("sinyal ke-1 tak boleh exit — malah exit(%d)", code)
	case msg := <-logs:
		if !strings.Contains(msg, "Ctrl+C") {
			t.Errorf("hint sinyal ke-1 = %q — mau menyebut Ctrl+C lagi", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sinyal ke-1 tak diproses dalam 2s")
	}
	if !stopflag.Stopped() {
		t.Error("sinyal ke-1 belum menyetel stopflag")
	}

	// Sinyal ke-2: paksa keluar 130.
	ch <- os.Interrupt
	select {
	case code := <-exits:
		if code != 130 {
			t.Errorf("forceExit = %d, want 130", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sinyal ke-2 tak memaksa exit dalam 2s")
	}
}
