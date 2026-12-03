package garuda

import (
	"os"
	"path/filepath"
	"sinta-scraper/internal/storage"
	"testing"
)

// ==== fixture_test.go — FixtureHomeMap (A3b approve 3 Des 2026) ====
//
// Pola e7gHomeMap (cmd/garuda) terintegrasi ke pipeline: fixture view-*.html
// offline → map journal_id → home URL + jumlah file tanpa link (jujur).

// TestFixtureHomeMap — fixture dgn link home → map terisi; file dgn id tak
// dikenal dilewati; file "Record Not Found" dihitung tanpaLink (jujur).
func TestFixtureHomeMap(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "fx.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	// j1 match garuda view/123; j2 match view/777 (file-nya NotFound).
	if err := st.UpsertGarudaMatch(storage.GarudaMatch{
		JournalID: 1, Status: "matched", GarudaID: 123,
		GarudaURL: "https://garuda.kemdiktisaintek.go.id/journal/view/123",
	}); err != nil {
		t.Fatalf("UpsertGarudaMatch j1: %v", err)
	}
	if err := st.UpsertGarudaMatch(storage.GarudaMatch{
		JournalID: 2, Status: "matched", GarudaID: 777,
		GarudaURL: "https://garuda.kemdiktisaintek.go.id/journal/view/777",
	}); err != nil {
		t.Fatalf("UpsertGarudaMatch j2: %v", err)
	}

	dir := t.TempDir()
	files := map[string]string{
		"view-123.html":   snippetView, // home https://ojs.contoh.org
		"view-777.html":   `<html><body><div>Record Not Found</div></body></html>`,
		"view-999.html":   `<html><body><h5><a href="https://x.example">Home Page</a></h5></body></html>`, // id tak dikenal
		"bukan-view.html": `<html></html>`,                                                                // nama file tak match pola
	}
	for name, isi := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(isi), 0o644); err != nil {
			t.Fatalf("tulis %s: %v", name, err)
		}
	}

	homes, tanpaLink, err := FixtureHomeMap(st, dir)
	if err != nil {
		t.Fatalf("FixtureHomeMap: %v", err)
	}
	if homes[1] != "https://ojs.contoh.org" {
		t.Errorf("homes[1] = %q — mau https://ojs.contoh.org", homes[1])
	}
	if _, ada := homes[2]; ada {
		t.Errorf("j2 NotFound tak boleh ada di map: %v", homes)
	}
	if tanpaLink != 1 {
		t.Errorf("tanpaLink = %d — mau 1 (hanya view-777; id tak dikenal & nama asing tak dihitung)", tanpaLink)
	}

	// Dir tak ada → map kosong + tanpaLink 0, TANPA error (skip halus).
	homes2, tl2, err := FixtureHomeMap(st, filepath.Join(dir, "tak-ada"))
	if err != nil {
		t.Errorf("dir tak ada seharusnya bukan error: %v", err)
	}
	if len(homes2) != 0 || tl2 != 0 {
		t.Errorf("dir tak ada → homes=%v tanpaLink=%d (mau kosong/0)", homes2, tl2)
	}
}
