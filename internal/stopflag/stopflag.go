// Package stopflag = penanda stop graceful GLOBAL (Tahap 2e).
//
// Sinyal pertama (Ctrl+C) → Request(): unit yang sedang berjalan diselesaikan
// dulu, lalu ringkasan + hint; stage berikutnya di-skip. Sinyal kedua → main
// paksa exit 130. Nilai disimpan atomic.Bool — aman dibaca dari
// dispatcher/worker sinta (goroutine) maupun loop stage (goroutine utama);
// repo tanpa t.Parallel jadi global ini aman antar test (Reset di tiap test).
package stopflag

import "sync/atomic"

var stopped atomic.Bool

// Request menandai permintaan stop graceful. Mengembalikan true BILA INI
// sinyal pertama (caller boleh cetak hint "Ctrl+C lagi untuk paksa keluar");
// false bila sudah pernah diminta — pemanggil (main) menafsirkan sinyal
// ke-2 sebagai paksa exit 130.
func Request() bool {
	return stopped.CompareAndSwap(false, true)
}

// Stopped = true setelah Request pertama. Dipakai stage sbg gate unit:
// cek di ATAS iterasi loop/dispatcher supaya unit yang sedang berjalan
// tetap tuntas (selesai dulu), baru berhenti.
func Stopped() bool {
	return stopped.Load()
}

// Reset hanya untuk test (repo tanpa t.Parallel → global aman).
func Reset() {
	stopped.Store(false)
}
