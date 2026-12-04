package main

// ==== autodetect.go — Tahap 2c: auto-detect opsi a (C resume adaptif) ====
//
// Keputusan path db saat -db KOSONG (approve user 3 Des 2026):
// kandidat TERBARU utk rank ini (latestRunDB: mtime — nama -db eksplisit
// bertanggal ikut kandidat) dibaca run_state-nya (0 GET, mode=ro):
//
//   - done             → run BARU unik (run lama tuntas; ingin lanjut db
//     lama = -db eksplisit)
//   - running|failed|stopped → RESUME kandidat itu (loud) — unit sudah
//     selesai dilewati checkpoint/idempoten, hanya sisa yang diulang
//   - absen (db lama tanpa penanda) → RESUME (loud + self-healing: DB
//     di-Open biasa → penanda terisi → jujur untuk run berikutnya)
//   - gagal dibuka/korup → run BARU + [PERINGATAN] (jangan rusak run baru
//     karena satu kandidat tak terbaca)
//   - tanpa kandidat → run BARU unik (perilaku B1 lama)
//
// -db eksplisit MENANG: tanpa auto-detect, tanpa pesan (perilaku lama —
// resume produksi eksplisit).

import (
	"fmt"
	"path/filepath"
	"strings"

	"sinta-scraper/internal/storage"
)

// autoNameDB = nama auto-name B1: <dir>/sinta-r<rankKey>-<runID>.db
// (rankKey = normalisasi sama dgn B1: koma/spasi → strip).
func autoNameDB(dir, rank, runID string) string {
	rankKey := strings.NewReplacer(",", "-", " ", "").Replace(rank)
	return filepath.Join(dir, fmt.Sprintf("sinta-r%s-%s.db", rankKey, runID))
}

// autoDetectDB = keputusan auto-detect opsi a. Mengembalikan path final +
// pesan loud ("" = diam, run baru tanpa kejutan). Lihat header file.
func autoDetectDB(dir, rank, runID string) (path, note string) {
	cand, ok := latestRunDB(dir, rank)
	if !ok {
		return autoNameDB(dir, rank, runID), ""
	}
	st, err := storage.OpenRO(cand)
	if err != nil {
		return autoNameDB(dir, rank, runID),
			fmt.Sprintf("[PERINGATAN] kandidat %s tidak bisa dibuka (%v) — run BARU dipakai", cand, err)
	}
	rs, err := st.RunState()
	st.Close()
	if err != nil {
		return autoNameDB(dir, rank, runID),
			fmt.Sprintf("[PERINGATAN] penanda kandidat %s tidak terbaca (%v) — run BARU dipakai", cand, err)
	}
	switch {
	case rs != nil && rs.Status == "done":
		return autoNameDB(dir, rank, runID), ""
	case rs == nil:
		return cand, fmt.Sprintf(
			"[RESUME] auto-detect: %s (db lama tanpa penanda — self-healing: penanda terisi otomatis saat run ini) — melanjutkan dari titik terakhir, hanya unit belum-selesai yang diulang (idempoten)",
			cand)
	default: // running | failed | stopped
		return cand, fmt.Sprintf(
			"[RESUME] auto-detect: %s (status %s) — melanjutkan dari titik terakhir, hanya unit belum-selesai yang diulang (idempoten)",
			cand, rs.Status)
	}
}

// resolveRunDB = keputusan AKHIR path db: -db eksplisit MENANG (perilaku
// lama, tanpa pesan); kosong → autoDetectDB. Dipakai main (blok B1).
func resolveRunDB(explicit, dir, rank, runID string) (path, note string) {
	if explicit != "" {
		return explicit, ""
	}
	return autoDetectDB(dir, rank, runID)
}
