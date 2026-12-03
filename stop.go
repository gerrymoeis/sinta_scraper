package main

import (
	"fmt"
	"os"
	"sinta-scraper/internal/stopflag"
)

// watchStopSignals = penangan sinyal stop graceful (Tahap 2e):
//   - sinyal PERTAMA → stopflag.Request(): unit berjalan diselesaikan dulu,
//     lalu ringkasan + hint; stage berikutnya di-skip; exit 130 di blok exit.
//   - sinyal KEDUA → forceExit(130) langsung (paksa; run_state tetap
//     "running" → auto-detect menyebut RESUME — idempoten, bukan korup).
//
// Pengiriman sinyal OS dari os/signal (stdlib, dipercaya); logika loop ini
// sengaja dipisah dgn parameter forceExit/logf supaya bisa diuji tanpa
// membunuh proses test.
func watchStopSignals(ch <-chan os.Signal, logf func(string, ...any), forceExit func(int)) {
	for range ch {
		if stopflag.Request() {
			logf("[STOP] diminta — unit yang sedang berjalan diselesaikan dulu, lalu ringkasan + hint. Ctrl+C LAGI untuk paksa keluar sekarang.")
		} else {
			logf("[STOP] sinyal ke-2 — paksa keluar sekarang (data aman: checkpoint idempoten, wal ter-checkpoint saat run berikut)")
			forceExit(130)
		}
	}
}

// runEndStatus = status penanda run_state akhir (Tahap 2a + 2e), dihitung
// SEBELUM MarkRunEnd di blok exit: failed (stageErr) > stopped (permintaan
// user) > failed (halaman sinta gagal) > done. Konsisten dgn exitCodeRun.
func runEndStatus(stageErr error, stopped bool, pagesFailed int) (status, detail string) {
	switch {
	case stageErr != nil:
		return "failed", stageErr.Error()
	case stopped:
		return "stopped", "permintaan user (graceful stop)"
	case pagesFailed > 0:
		return "failed", fmt.Sprintf("%d halaman sinta gagal", pagesFailed)
	}
	return "done", ""
}

// exitCodeRun = urutan exit code jujur (Tahap 2e): stageErr → 1 · stop →
// 130 · halaman sinta gagal → 1 · tuntas → 0. Stop mengalahkan halaman
// gagal (yang tetap diulang oleh resume), tapi TIDAK mengalahkan error
// stage (penyebab nyata lebih penting utk diagnosis).
func exitCodeRun(stageErr error, stopped bool, pagesFailed int) int {
	switch {
	case stageErr != nil:
		return 1
	case stopped:
		return 130
	case pagesFailed > 0:
		return 1
	}
	return 0
}
