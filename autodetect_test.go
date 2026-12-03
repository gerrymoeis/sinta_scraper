package main

// ==== autodetect_test.go — Tahap 2c: auto-detect opsi a ====
//
// Keputusan path db saat -db KOSONG (approve user 3 Des 2026 — opsi a):
//   - kandidat TERBARU (regex ketat) berstatus done → run BARU unik
//   - running|failed|stopped|absen(db lama) → RESUME kandidat (loud)
//   - kandidat gagal dibuka → run BARU + warning
//   - tanpa kandidat → run BARU unik
//   - -db eksplisit MENANG (tanpa auto-detect)

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/storage"

	_ "modernc.org/sqlite"
)

// seedStateDB menyiapkan kandidat dgn status run_state tertentu:
// "done" | "running" | "stopped" | "old" (db lama — tabel dibuang) |
// "corrupt" (bukan sqlite).
func seedStateDB(t *testing.T, path, status string) {
	t.Helper()
	if status == "corrupt" {
		if err := os.WriteFile(path, []byte("bukan file sqlite sama sekali"), 0644); err != nil {
			t.Fatalf("tulis kandidat korup: %v", err)
		}
		return
	}
	st, err := storage.Open(path)
	if err != nil {
		t.Fatalf("Open fixture %s: %v", path, err)
	}
	if err := st.MarkRunStart("fixture", "all", "1"); err != nil {
		t.Fatalf("MarkRunStart fixture: %v", err)
	}
	switch status {
	case "done":
		if err := st.MarkRunEnd("done", ""); err != nil {
			t.Fatalf("MarkRunEnd fixture: %v", err)
		}
	case "stopped":
		if err := st.MarkRunEnd("stopped", "user stop"); err != nil {
			t.Fatalf("MarkRunEnd fixture: %v", err)
		}
	}
	st.Close()
	if status == "old" {
		// db lama: buang penanda — pola TestRunStateAbsen.
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
		if err != nil {
			t.Fatalf("buka fixture utk DROP: %v", err)
		}
		defer db.Close()
		if _, err := db.Exec(`DROP TABLE run_state`); err != nil {
			t.Fatalf("DROP run_state fixture: %v", err)
		}
	}
}

// TestAutoDetectDB — 7 skenario keputusan (tiap skenario dir sendiri).
func TestAutoDetectDB(t *testing.T) {
	t.Run("TanpaKandidatJadiRunBaru", func(t *testing.T) {
		dir := t.TempDir()
		path, note := autoDetectDB(dir, "1", "20261203_120000")
		want := filepath.Join(dir, "sinta-r1-20261203_120000.db")
		if path != want || note != "" {
			t.Errorf("autoDetectDB = (%q, %q) — mau run BARU tanpa pesan", path, note)
		}
	})

	t.Run("KandidatDoneJadiRunBaru", func(t *testing.T) {
		dir := t.TempDir()
		seedStateDB(t, filepath.Join(dir, "sinta-r1-20261203_070703.db"), "done")
		path, note := autoDetectDB(dir, "1", "20261204_000000")
		want := filepath.Join(dir, "sinta-r1-20261204_000000.db")
		if path != want || note != "" {
			t.Errorf("autoDetectDB = (%q, %q) — mau run BARU (kandidat done)", path, note)
		}
	})

	t.Run("KandidatRunningJadiResume", func(t *testing.T) {
		dir := t.TempDir()
		cand := filepath.Join(dir, "sinta-r1-20261203_070703.db")
		seedStateDB(t, cand, "running")
		path, note := autoDetectDB(dir, "1", "20261204_000000")
		if path != cand {
			t.Errorf("path = %q — mau RESUME kandidat %q", path, cand)
		}
		if !strings.Contains(note, "[RESUME]") || !strings.Contains(note, "running") {
			t.Errorf("note = %q — mau pesan loud [RESUME] + status running", note)
		}
	})

	t.Run("KandidatStoppedJadiResume", func(t *testing.T) {
		dir := t.TempDir()
		cand := filepath.Join(dir, "sinta-r1-20261203_070703.db")
		seedStateDB(t, cand, "stopped")
		path, note := autoDetectDB(dir, "1", "20261204_000000")
		if path != cand || !strings.Contains(note, "stopped") {
			t.Errorf("autoDetectDB = (%q, %q) — mau RESUME kandidat stopped", path, note)
		}
	})

	t.Run("DbLamaTanpaPenandaJadiResumeSelfHealing", func(t *testing.T) {
		dir := t.TempDir()
		cand := filepath.Join(dir, "sinta-r1-20261203_070703.db")
		seedStateDB(t, cand, "old")
		path, note := autoDetectDB(dir, "1", "20261204_000000")
		if path != cand {
			t.Errorf("path = %q — mau RESUME db lama %q", path, cand)
		}
		if !strings.Contains(note, "[RESUME]") || !strings.Contains(note, "tanpa penanda") {
			t.Errorf("note = %q — mau pesan loud [RESUME] + 'tanpa penanda'", note)
		}
	})

	t.Run("KandidatKorupJadiRunBaruDenganWarning", func(t *testing.T) {
		dir := t.TempDir()
		seedStateDB(t, filepath.Join(dir, "sinta-r1-20261203_070703.db"), "corrupt")
		path, note := autoDetectDB(dir, "1", "20261204_000000")
		want := filepath.Join(dir, "sinta-r1-20261204_000000.db")
		if path != want {
			t.Errorf("path = %q — mau run BARU (kandidat korup)", path)
		}
		if !strings.Contains(note, "[PERINGATAN]") {
			t.Errorf("note = %q — mau warning [PERINGATAN]", note)
		}
	})

	t.Run("TerbaruMenangAntarStatus", func(t *testing.T) {
		// lama=running, baru=done → terbaru (done) menang → run BARU.
		dir := t.TempDir()
		seedStateDB(t, filepath.Join(dir, "sinta-r1-20261201_000000.db"), "running")
		seedStateDB(t, filepath.Join(dir, "sinta-r1-20261202_000000.db"), "done")
		path, _ := autoDetectDB(dir, "1", "20261203_000000")
		if want := filepath.Join(dir, "sinta-r1-20261203_000000.db"); path != want {
			t.Errorf("path = %q — mau run BARU (kandidat TERBARU done)", path)
		}

		// lama=done, baru=running → terbaru (running) menang → RESUME.
		dir2 := t.TempDir()
		seedStateDB(t, filepath.Join(dir2, "sinta-r1-20261201_000000.db"), "done")
		cand := filepath.Join(dir2, "sinta-r1-20261202_000000.db")
		seedStateDB(t, cand, "running")
		path2, note2 := autoDetectDB(dir2, "1", "20261203_000000")
		if path2 != cand || !strings.Contains(note2, "[RESUME]") {
			t.Errorf("autoDetectDB = (%q, %q) — mau RESUME kandidat TERBARU running", path2, note2)
		}
	})

	t.Run("RankLainBukanKandidat", func(t *testing.T) {
		dir := t.TempDir()
		seedStateDB(t, filepath.Join(dir, "sinta-r2-20261203_070703.db"), "running")
		path, note := autoDetectDB(dir, "1", "20261204_000000")
		want := filepath.Join(dir, "sinta-r1-20261204_000000.db")
		if path != want || note != "" {
			t.Errorf("autoDetectDB = (%q, %q) — mau run BARU rank-1 (kandidat r2 diabaikan)", path, note)
		}
	})
}

// TestResolveRunDBEksplisitMenang — -db eksplisit = perilaku lama, tanpa
// auto-detect dan tanpa pesan (user tahu path yang diketiknya).
func TestResolveRunDBEksplisitMenang(t *testing.T) {
	dir := t.TempDir()
	seedStateDB(t, filepath.Join(dir, "sinta-r1-20261203_070703.db"), "running")
	path, note := resolveRunDB(filepath.Join(dir, "produksi.db"), dir, "1", "20261204_000000")
	if path != filepath.Join(dir, "produksi.db") || note != "" {
		t.Errorf("resolveRunDB = (%q, %q) — -db eksplisit MENANG tanpa pesan", path, note)
	}
}
