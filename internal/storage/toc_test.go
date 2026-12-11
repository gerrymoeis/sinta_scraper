package storage

import (
	"path/filepath"
	"sinta-scraper/internal/sinta"
	"strings"
	"testing"
)

// seedTOCStats = 2 jurnal stats: jid 1 campuran (2 issue_url terisi +
// 1 dup URL + 1 kosong) · jid 2 crossref-only (semua issue_url kosong).
func seedTOCStats(t *testing.T, st *Store) {
	t.Helper()
	if _, err := st.UpsertJournals([]sinta.Journal{
		{ID: 1, Name: "Jurnal A", SintaRank: 1, SourcePage: 1},
		{ID: 2, Name: "Jurnal B", SintaRank: 1, SourcePage: 1},
	}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	rows := []VolumeStatsRow{
		{
			JournalID: 1, AnchorYear: 2025, WindowStart: 2023, WindowEnd: 2025,
			IssuesJSON: `[{"vol":11,"no":1,"year":2025,"issue_url":"https://j.test/issue/view/9"},
				{"vol":11,"no":2,"year":2025,"issue_url":"https://j.test/issue/view/10"},
				{"vol":10,"no":1,"year":2024,"issue_url":"https://j.test/issue/view/9"},
				{"vol":9,"no":1,"year":2023,"issue_url":""}]`,
			Source: "ojs", IsComplete: true, ProvenanceJSON: `{"archive":"ok"}`,
		},
		{
			JournalID: 2, AnchorYear: 2025, WindowStart: 2023, WindowEnd: 2025,
			IssuesJSON: `[{"vol":3,"no":1,"year":2025,"issue_url":""}]`,
			Source:     "crossref", IsComplete: true, ProvenanceJSON: `{"crossref":"ok"}`,
		},
	}
	for _, r := range rows {
		if err := st.UpsertVolumeStats(r); err != nil {
			t.Fatalf("UpsertVolumeStats jid %d: %v", r.JournalID, err)
		}
	}
}

// TestTOCJournalTargets — Tahap D/S2b: pilih issue_url terisi + dedup
// URL + jid tanpa stats = ERROR (scope salah tak pernah sunyi).
func TestTOCJournalTargets(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "toc.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedTOCStats(t, st)

	// Tanpa jids = semua jurnal ber-stats dgn issue_url terisi.
	got, err := st.TOCJournalTargets(nil)
	if err != nil {
		t.Fatalf("targets(nil): %v", err)
	}
	if len(got) != 1 || got[0].JournalID != 1 {
		t.Fatalf("targets(nil) = %+v — mau hanya jid 1 (jid 2 crossref-only tanpa URL)", got)
	}
	// 4 entri → 1 kosong dibuang + 1 dup URL dibuang = 2 issue.
	if len(got[0].Issues) != 2 {
		t.Fatalf("issues = %d (%+v) — mau 2 (drop kosong + dedup URL)", len(got[0].Issues), got[0].Issues)
	}
	if got[0].Issues[0].IssueURL != "https://j.test/issue/view/9" ||
		got[0].Issues[0].Vol != 11 || got[0].Issues[0].No != 1 || got[0].Issues[0].Year != 2025 {
		t.Errorf("issue[0] = %+v — mau vol11/no1/2025 view/9 (urut JSON, pertama menang)", got[0].Issues[0])
	}
	if got[0].Issues[1].IssueURL != "https://j.test/issue/view/10" {
		t.Errorf("issue[1] = %+v — mau view/10 (view/9 kedua = dup dibuang)", got[0].Issues[1])
	}

	// Dengan jids scope = subset.
	got, err = st.TOCJournalTargets([]int64{2})
	if err != nil {
		t.Fatalf("targets([2]): %v", err)
	}
	if len(got) != 0 {
		t.Errorf("targets([2]) = %+v — mau 0 (stats ada tapi nol issue_url = sah, halus)", got)
	}

	// jid tanpa baris stats = ERROR (typo/scope salah).
	if _, err := st.TOCJournalTargets([]int64{999}); err == nil ||
		!strings.Contains(err.Error(), "999") {
		t.Errorf("targets([999]) err = %v — mau error menyebut 999", err)
	}
	// Campuran valid+invalid = tetap error (tak ada hasil parsial sunyi).
	if _, err := st.TOCJournalTargets([]int64{1, 999}); err == nil {
		t.Error("targets([1,999]) harus error — jid hilang tak boleh sunyi")
	}
}

// TestUpsertArticleSourceToc — whitelist diperluas (Q-D3): source `toc`
// sah utk baris + children; nilai liar tetap ditolak.
func TestUpsertArticleSourceToc(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "toc3.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedArticleJournal(t, st, 7)

	row := fullArticleRow(7)
	row.Source = ArticleSourceToc
	row.RecordID = "https://j.test/index.php/j/article/view/777"
	row.Authors = []AuthorRow{{Name: "A. Penulis", Source: ArticleSourceToc}}
	row.Subjects = []SubjectRow{{Subject: "hukum", Source: ArticleSourceToc}}
	if err := st.UpsertArticle(row); err != nil {
		t.Fatalf("insert source=toc harus DITERIMA: %v", err)
	}
	got, err := st.Articles(7)
	if err != nil || len(got) != 1 || got[0].Source != ArticleSourceToc {
		t.Fatalf("Articles = %d baris source=%v err=%v — mau 1 baris source=toc", len(got), got, err)
	}
	if !ValidMetaSource(ArticleSourceToc) {
		t.Error("ValidMetaSource('toc') harus true")
	}
	// Whitelist lama utuh: nilai liar tetap ditolak.
	bad := fullArticleRow(7)
	bad.RecordID = "rec-x"
	bad.Source = "scraping"
	if err := st.UpsertArticle(bad); err == nil {
		t.Error("source 'scraping' harusnya TETAP ditolak")
	}
}
