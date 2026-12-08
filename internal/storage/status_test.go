package storage

import (
	"path/filepath"
	"sinta-scraper/internal/sinta"
	"testing"
)

// ==== status_test.go — Tahap 2a (C resume adaptif): run_state + OpenRO +
// StatusReport. Semua uji TANPA jaringan (0 GET by design).

// TestRunStateLifecycle — MarkRunStart → "running"; MarkRunEnd → status
// final + finished_at. Satu baris per DB (id=1), ditimpa tiap run.
func TestRunStateLifecycle(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "rs.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	if err := st.MarkRunStart("run1", "all", "1"); err != nil {
		t.Fatalf("MarkRunStart: %v", err)
	}
	rs, err := st.RunState()
	if err != nil {
		t.Fatalf("RunState: %v", err)
	}
	if rs == nil {
		t.Fatal("RunState nil setelah MarkRunStart")
	}
	if rs.Status != "running" || rs.RunID != "run1" || rs.Stages != "all" || rs.Rank != "1" {
		t.Errorf("RunState = %+v — mau running/run1/all/1", rs)
	}
	if rs.FinishedAt != "" {
		t.Errorf("FinishedAt = %q — harus kosong saat running", rs.FinishedAt)
	}

	if err := st.MarkRunEnd("done", ""); err != nil {
		t.Fatalf("MarkRunEnd: %v", err)
	}
	rs2, err := st.RunState()
	if err != nil {
		t.Fatalf("RunState ke-2: %v", err)
	}
	if rs2.Status != "done" || rs2.FinishedAt == "" {
		t.Errorf("RunState = %+v — mau done + finished_at terisi", rs2)
	}

	// Run ke-2 menimpa penuh (penanda = "run terakhir", bukan riwayat).
	if err := st.MarkRunStart("run2", "sinta", "2"); err != nil {
		t.Fatalf("MarkRunStart ke-2: %v", err)
	}
	rs3, _ := st.RunState()
	if rs3.Status != "running" || rs3.RunID != "run2" || rs3.FinishedAt != "" {
		t.Errorf("RunState = %+v — mau running/run2/finished kosong (timpa penuh)", rs3)
	}
}

// TestRunStateAbsen — DB tanpa tabel run_state (db lama) → (nil, nil):
// status "unknown" yang jujur, bukan error.
func TestRunStateAbsen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := st.db.Exec(`DROP TABLE run_state`); err != nil {
		t.Fatalf("DROP run_state: %v", err)
	}
	st.Close()

	ro, err := OpenRO(path)
	if err != nil {
		t.Fatalf("OpenRO: %v", err)
	}
	defer ro.Close()
	rs, err := ro.RunState()
	if err != nil {
		t.Fatalf("RunState db-lama: %v", err)
	}
	if rs != nil {
		t.Errorf("RunState = %+v — mau nil (db lama tanpa penanda)", rs)
	}
}

// TestOpenROTanpaDDLDanTanpaTulis — OpenRO: (a) TIDAK menjalankan schema
// (bukti: tabel run_state yang di-drop tidak muncul lagi), (b) menolak
// tulis (mode=ro — jalur baca murni utk -status).
func TestOpenROTanpaDDLDanTanpaTulis(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := st.db.Exec(`DROP TABLE run_state`); err != nil {
		t.Fatalf("DROP run_state: %v", err)
	}
	st.Close()

	ro, err := OpenRO(path)
	if err != nil {
		t.Fatalf("OpenRO: %v", err)
	}
	defer ro.Close()

	// (a) tanpa DDL: query run_state tetap "no such table" → RunState nil.
	if rs, err := ro.RunState(); err != nil || rs != nil {
		t.Errorf("RunState = (%v, %v) — mau (nil, nil): OpenRO tak boleh menjalankan DDL", rs, err)
	}
	// (b) tanpa tulis.
	if err := ro.MarkRunStart("x", "y", "1"); err == nil {
		t.Error("MarkRunStart via OpenRO harus GAGAL (baca murni)")
	}
}

// TestStatusReport — angka per stage dari query yang sudah teruji; 0 GET.
// Seed: 2 jurnal rank-1; stage sebagian terisi (match 2/2, view 1/2,
// resolved 1/2, volume 1/2, corpus 1/2) + checkpoint 3 halaman.
func TestStatusReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rep.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	seedStatusFixture(t, st)

	rep, err := st.StatusReport([]int{1}, "rank-1")
	if err != nil {
		t.Fatalf("StatusReport: %v", err)
	}
	if rep.Journals != 2 {
		t.Errorf("Journals = %d — mau 2", rep.Journals)
	}
	if rep.SintaPages != 3 {
		t.Errorf("SintaPages = %d — mau 3", rep.SintaPages)
	}
	if rep.GarudaMatched != 2 || rep.GarudaTarget != 2 {
		t.Errorf("garuda match = %d/%d — mau 2/2", rep.GarudaMatched, rep.GarudaTarget)
	}
	if rep.GarudaViewDone != 1 || rep.GarudaViewTarget != 2 {
		t.Errorf("garuda view = %d/%d — mau 1/2", rep.GarudaViewDone, rep.GarudaViewTarget)
	}
	if rep.OjsResolved != 1 || rep.OjsTarget != 2 {
		t.Errorf("ojs = %d/%d — mau 1/2", rep.OjsResolved, rep.OjsTarget)
	}
	if rep.VolComplete != 1 || rep.VolTarget != 2 {
		t.Errorf("volume = %d/%d — mau 1/2", rep.VolComplete, rep.VolTarget)
	}
	if rep.CorpusComplete != 1 || rep.CorpusTarget != 2 {
		t.Errorf("corpus = %d/%d — mau 1/2", rep.CorpusComplete, rep.CorpusTarget)
	}
	// Kolom journals.oai_partial (doc 46): awal semua NULL → 0 terukur.
	if rep.CorpusOAIMeasured != 0 || rep.CorpusOAIPartial != 0 {
		t.Errorf("oai (terukur,partial) = %d/%d — mau 0/0 (belum pernah ditulis)", rep.CorpusOAIMeasured, rep.CorpusOAIPartial)
	}
	// Setelah satu jurnal diukur defisit → terukur=1, partial=1.
	if err := st.SetOAIPartial(1, true); err != nil {
		t.Fatalf("SetOAIPartial: %v", err)
	}
	rep2, err := st.StatusReport([]int{1}, "rank-1")
	if err != nil {
		t.Fatalf("StatusReport ke-2: %v", err)
	}
	if rep2.CorpusOAIMeasured != 1 || rep2.CorpusOAIPartial != 1 {
		t.Errorf("oai (terukur,partial) = %d/%d — mau 1/1 setelah SetOAIPartial(1,true)",
			rep2.CorpusOAIMeasured, rep2.CorpusOAIPartial)
	}
	if rep.Run == nil || rep.Run.Status != "running" {
		t.Errorf("Run = %+v — mau baris running dari seed", rep.Run)
	}

	// Scope rank di luar isi db → nol (bukan error).
	empty, err := st.StatusReport([]int{5}, "rank-5")
	if err != nil {
		t.Fatalf("StatusReport rank-5: %v", err)
	}
	if empty.Journals != 0 || empty.OjsTarget != 0 {
		t.Errorf("scope kosong = %+v — mau semua nol", empty)
	}
}

// seedStatusFixture = 2 jurnal rank-1 dgn progres separuh per stage
// (hanya memakai writer resmi yang sudah teruji).
func seedStatusFixture(t *testing.T, st *Store) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{
		{ID: 1, Name: "J1", SintaRank: 1, SourcePage: 1},
		{ID: 2, Name: "J2", SintaRank: 1, SourcePage: 1},
	}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for p := 1; p <= 3; p++ {
		if err := st.MarkPageCompleted("rank-1", p); err != nil {
			t.Fatalf("MarkPageCompleted: %v", err)
		}
	}
	// garuda: match penuh (2/2); view baru 1 yang done (j1 flag, j2 tanpa).
	for id := int64(1); id <= 2; id++ {
		if err := st.UpsertGarudaMatch(GarudaMatch{
			JournalID: id, Status: "matched", GarudaID: 100 + id,
			GarudaURL: "https://garuda.example/view/1", Title: "T",
		}); err != nil {
			t.Fatalf("UpsertGarudaMatch: %v", err)
		}
	}
	if err := st.SetPhase2(1, "", []string{"VIEW_DONE"}, nil, ""); err != nil {
		t.Fatalf("SetPhase2 VIEW_DONE: %v", err)
	}
	// ojs: j1 terminal SOURCE_RESOLVED; j2 belum.
	if err := st.SetPhase2(1, "", []string{"SOURCE_RESOLVED"}, nil, ""); err != nil {
		t.Fatalf("SetPhase2 SOURCE_RESOLVED: %v", err)
	}
	// volume: j1 is_complete=1; j2 baris parsial (0).
	if err := st.UpsertVolumeStats(VolumeStatsRow{JournalID: 1, AnchorYear: 2024,
		IssuesJSON: "[]", ProvenanceJSON: "{}", Source: "ojs", IsComplete: true}); err != nil {
		t.Fatalf("UpsertVolumeStats j1: %v", err)
	}
	if err := st.UpsertVolumeStats(VolumeStatsRow{JournalID: 2, AnchorYear: 2024,
		IssuesJSON: "[]", ProvenanceJSON: "{}", Source: "ojs", IsComplete: false}); err != nil {
		t.Fatalf("UpsertVolumeStats j2: %v", err)
	}
	// corpus: j1 artikel complete; j2 artikel parsial.
	if err := st.UpsertArticle(ArticleRow{JournalID: 1, RecordID: "r1", Title: "A1",
		ArticleURL: "https://x/1", Language: "id", LicenseStatus: "unknown",
		Source: "oai", IsComplete: true}); err != nil {
		t.Fatalf("UpsertArticle j1: %v", err)
	}
	if err := st.UpsertArticle(ArticleRow{JournalID: 2, RecordID: "r2", Title: "A2",
		ArticleURL: "https://x/2", Language: "id", LicenseStatus: "unknown",
		Source: "oai", IsComplete: false}); err != nil {
		t.Fatalf("UpsertArticle j2: %v", err)
	}
	// penanda run.
	if err := st.MarkRunStart("runX", "all", "1"); err != nil {
		t.Fatalf("MarkRunStart: %v", err)
	}
}
