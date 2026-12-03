package main

// ==== status_cli_test.go — Tahap 2b: flag -status (0 GET, tanpa artefak) ====
//
// 3 kasus: (1) latestRunDB — regex ketat (backup/rank-lain tertolak, terbaru
// menang) · (2) formatStatus — isi laporan + 3 varian saran resume ·
// (3) runStatus — handler e2e: explicit db → 0, tanpa kandidat → 0 + pesan,
// db hilang → 1.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/storage"
)

// TestLatestRunDB — kandidat auto-detect utk -status: file
// sinta-r<rankKey>-<ts>.db TERBARU; .bak / rank lain / nama bebas tertolak.
func TestLatestRunDB(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"sinta-r1-20261202_010000.db",
		"sinta-r1-20261203_070703.db",
		"sinta-r1-20261203_070703.preA1.bak.db", // backup .preA1.bak — tertolak
		"sinta-r1-20261201_000000.db.bak",       // ekstensi .bak — tertolak
		"sinta-r2-20261204_090000.db",           // rank lain — tertolak utk rank 1
		"sinta-r1-source.db",                    // nama bebas tanpa ts — tertolak
		"random.db",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0644); err != nil {
			t.Fatalf("siapkan fixture %s: %v", name, err)
		}
	}

	got, ok := latestRunDB(dir, "1")
	if !ok || filepath.Base(got) != "sinta-r1-20261203_070703.db" {
		t.Errorf("latestRunDB(rank 1) = %q,%v — mau kandidat terbaru 20261203_070703", got, ok)
	}
	got2, ok2 := latestRunDB(dir, "2")
	if !ok2 || filepath.Base(got2) != "sinta-r2-20261204_090000.db" {
		t.Errorf("latestRunDB(rank 2) = %q,%v — mau sinta-r2", got2, ok2)
	}
	if _, ok := latestRunDB(dir, "3"); ok {
		t.Error("latestRunDB(rank 3) harus ok=false — tak ada kandidat")
	}
	if _, ok := latestRunDB(filepath.Join(dir, "belum-ada"), "1"); ok {
		t.Error("latestRunDB(dir tak ada) harus ok=false")
	}
}

// TestFormatStatus — isi laporan + saran resume utk 3 kondisi run_state:
// running → RESUME · done → run BARU + -db · tanpa penanda → RESUME.
func TestFormatStatus(t *testing.T) {
	rep := &storage.StatusReport{
		Journals: 2, SintaPages: 3,
		GarudaMatched: 2, GarudaTarget: 2,
		GarudaViewDone: 1, GarudaViewTarget: 2,
		OjsResolved: 1, OjsTarget: 2,
		VolComplete: 1, VolTarget: 2,
		CorpusComplete: 1, CorpusTarget: 2,
		Run: &storage.RunState{
			Status: "running", RunID: "runX", Stages: "all",
			Rank: "1", StartedAt: "2026-12-03T07:07:03Z",
		},
	}

	out := formatStatus("data/x.db", "auto-detect", rep)
	for _, want := range []string{
		"data/x.db",
		"running",
		"sinta     = 3 halaman",
		"match 2/2",
		"view 1/2",
		"resolved 1/2",
		"complete 1/2",
		"RESUME",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("formatStatus (running) kurang %q:\n%s", want, out)
		}
	}

	rep.Run.Status, rep.Run.FinishedAt = "done", "2026-12-03T09:00:00Z"
	out2 := formatStatus("data/x.db", "auto-detect", rep)
	for _, want := range []string{"done", "run BARU", "-db data/x.db"} {
		if !strings.Contains(out2, want) {
			t.Errorf("formatStatus (done) kurang %q:\n%s", want, out2)
		}
	}

	rep.Run = nil
	out3 := formatStatus("data/x.db", "auto-detect", rep)
	for _, want := range []string{"TANPA PENANDA", "RESUME"} {
		if !strings.Contains(out3, want) {
			t.Errorf("formatStatus (tanpa penanda) kurang %q:\n%s", want, out3)
		}
	}
}

// TestRunStatusExplicitDB — handler e2e dgn -db eksplisit: exit 0, laporan
// berisi status + saran RESUME (db stopped).
func TestRunStatusExplicitDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sinta-r1-20261203_070703.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.MarkRunStart("runX", "all", "1"); err != nil {
		t.Fatalf("MarkRunStart: %v", err)
	}
	if err := st.MarkRunEnd("stopped", "user stop (Ctrl+C)"); err != nil {
		t.Fatalf("MarkRunEnd: %v", err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if code := runStatus(&out, &errOut, dir, dbPath, "1", "", ""); code != 0 {
		t.Fatalf("exit = %d (mau 0); stderr: %s", code, errOut.String())
	}
	for _, want := range []string{"stopped", "user stop", "RESUME"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("laporan kurang %q:\n%s", want, out.String())
		}
	}
}

// TestRunStatusTanpaKandidat — tanpa -db & tanpa kandidat auto: exit 0 +
// pesan jujur (bukan error).
func TestRunStatusTanpaKandidat(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runStatus(&out, &errOut, t.TempDir(), "", "1", "", ""); code != 0 {
		t.Errorf("exit = %d (mau 0); stderr: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "belum ada") {
		t.Errorf("pesan 'belum ada' tidak ditemukan:\n%s", out.String())
	}
}

// TestRunStatusDBHilang — -db eksplisit menunjuk file tak ada: exit 1
// (jujur — user mengetik path spesifik, jangan senyap).
func TestRunStatusDBHilang(t *testing.T) {
	var out, errOut bytes.Buffer
	hilang := filepath.Join(t.TempDir(), "nope.db")
	if code := runStatus(&out, &errOut, t.TempDir(), hilang, "1", "", ""); code != 1 {
		t.Errorf("exit = %d (mau 1); stdout: %s", code, out.String())
	}
	if !strings.Contains(errOut.String(), "tidak") {
		t.Errorf("pesan error tidak ditemukan:\n%s", errOut.String())
	}
}

// TestResumeCommand — Tahap 2d: saran command resume = os.Args + -db
// dijamin ada (replace bila sudah ada, termasuk bentuk -db=…).
func TestResumeCommand(t *testing.T) {
	// tanpa -db → append di akhir.
	got := resumeCommand([]string{"sinta-scraper.exe", "-stages", "all", "-rank", "1"}, "data/x.db")
	if !strings.Contains(got, "-stages all -rank 1") || !strings.HasSuffix(got, "-db data/x.db") {
		t.Errorf("tanpa -db = %q — mau argumen asli utuh + -db di akhir", got)
	}

	// -db terpisah sudah ada → value DIGANTI (bukan dobel).
	got2 := resumeCommand([]string{"exe", "-db", "old.db", "-rank", "2"}, "new.db")
	if !strings.Contains(got2, "-db new.db") || strings.Contains(got2, "old.db") {
		t.Errorf("-db terpisah = %q — mau value lama terganti, tanpa duplikat", got2)
	}

	// bentuk -db=old.db → juga diganti.
	got3 := resumeCommand([]string{"exe", "-rank", "2", "-db=old.db"}, "new.db")
	if !strings.Contains(got3, "-db=new.db") || strings.Contains(got3, "old.db") {
		t.Errorf("-db=… = %q — mau value lama terganti", got3)
	}

	// -db menggantung tanpa value → tetap diberi value.
	got4 := resumeCommand([]string{"exe", "-stages", "ojs", "-db"}, "new.db")
	if !strings.Contains(got4, "-db new.db") {
		t.Errorf("-db menggantung = %q — mau -db new.db", got4)
	}

	// path berspasi → dikutip (bisa langsung di-copy ke PowerShell).
	got5 := resumeCommand([]string{"exe"}, "data/my db.db")
	if !strings.Contains(got5, `-db "data/my db.db"`) {
		t.Errorf("path spasi = %q — mau dikutip", got5)
	}
}
