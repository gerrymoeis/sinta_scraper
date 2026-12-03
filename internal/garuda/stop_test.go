package garuda

import (
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/stopflag"
	"sinta-scraper/internal/storage"
)

// TestRunGarudaStageStop — Tahap 2e: stop SEBELUM stage → loop harvest
// break di unit ke-0 (0 GET) → gerbang antar sub-fase → rep STOPPED sebelum
// sub-fase 2 (subject_map); Verified=false, error nil (bukan kegagalan).
func TestRunGarudaStageStop(t *testing.T) {
	stopflag.Reset()
	defer stopflag.Reset()
	stopflag.Request()

	st, err := storage.Open(filepath.Join(t.TempDir(), "stop.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Stop", SintaRank: 1, SourcePage: 1, PrintISSN: "1234-5678",
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}

	rep, err := RunGarudaStage(st, StageConfig{FixturesDir: t.TempDir()})
	if err != nil {
		t.Fatalf("RunGarudaStage: %v", err)
	}
	if rep.Verified {
		t.Error("Verified = true saat stop")
	}
	if !strings.HasPrefix(rep.VerifyMsg, "STOPPED") {
		t.Errorf("VerifyMsg = %q — mau diawali STOPPED", rep.VerifyMsg)
	}
	if rep.Target != 1 {
		t.Errorf("Target = %d — mau 1 (target terbaca sebelum gerbang)", rep.Target)
	}
	if rep.Harvest == nil {
		t.Fatal("Harvest nil — sub-fase 1 seharusnya terbuka lalu berhenti di gerbang")
	}
	h := rep.Harvest
	if h.Matched+h.NotFound+h.Ambiguous+h.Skipped+h.Errors != 0 {
		t.Errorf("harvest memproses %d baris — mau 0 (break sebelum unit pertama)",
			h.Matched+h.NotFound+h.Ambiguous+h.Skipped+h.Errors)
	}
	if rep.Map != nil && (rep.Map.Filled != 0 || rep.Map.FetchedArea) {
		t.Errorf("sub-fase 2 (subject_map) jalan saat stop: filled=%d fetchedArea=%v",
			rep.Map.Filled, rep.Map.FetchedArea)
	}
}
