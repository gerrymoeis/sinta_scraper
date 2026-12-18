package ojs

import (
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== ojserror_test.go — poin 1 E5: journals.ojs_error sbg bukti jujur ====
//
// Spek E5 butir 2: jurnal yang TETAP pending setelah run wajib punya
// ojs_error terisi (bukti nyata), bukan kosong. Sebelum E5 kolom ini tak
// pernah ditulis kode mana pun (temuan run-1/2 — bahkan 16 dead lama kosong).
// Jalur: gagal (canonical/tanpa kandidat/policy) → tulis bukti; terminal
// sukses → HAPUS (bukti basi dari run lama tak boleh bertahan).

// TestOjsErrorGagalTerisi — canonical gagal (403 campuran = situs masih ada)
// → tetap pending TAPI ojs_error berisi bukti: status kandidat + flags.
func TestOjsErrorGagalTerisi(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "ojserr.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {body: []byte("<html>Just a moment</html>"), status: 403, final: "https://j1.test/"},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.NoCanonical != 1 {
		t.Fatalf("NoCanonical = %d — mau 1 (403 campuran)", rep.NoCanonical)
	}
	msg, err := st.OjsError(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "canonical gagal") || !strings.Contains(msg, "403") {
		t.Errorf("ojs_error = %q — mau bukti 'canonical gagal' dgn status kandidat 403", msg)
	}
	status, _, err := st.OjsStatus(1)
	if err != nil {
		t.Fatal(err)
	}
	if status != "pending" {
		t.Errorf("ojs_status = %q — mau pending (403 campuran = situs masih ada, bisa pulih)", status)
	}
}

// TestOjsErrorTanpaKandidat — jurnal 0 kandidat URL → 0 GET, tapi tetap
// wajib ber-bukti (NoCandidate juga non-terminal).
func TestOjsErrorTanpaKandidat(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "ojsnc.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{}, "")

	g := &fakeGetter{responses: map[string]fakeResp{}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.NoCandidate != 1 {
		t.Fatalf("NoCandidate = %d — mau 1", rep.NoCandidate)
	}
	msg, err := st.OjsError(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "kandidat") {
		t.Errorf("ojs_error = %q — mau bukti tanpa kandidat", msg)
	}
}

// TestOjsErrorDihapusSaatTerminal — bukti lama (dari run gagal sebelumnya)
// wajib DIHAPUS saat jurnal akhirnya terminal sukses (evidence tak basi).
func TestOjsErrorDihapusSaatTerminal(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "ojsclear.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")
	// Bukti gagal LAMA (seolah run sebelumnya gagal).
	if err := st.SetOjsError(1, "canonical gagal lama: kandidat=403"); err != nil {
		t.Fatalf("SetOjsError: %v", err)
	}

	g := &fakeGetter{responses: map[string]fakeResp{
		"https://j1.test/": {
			body:   homeOJS(true),
			status: 200,
			final:  "https://j1.test/",
		},
		"https://j1.test/index.php/about/fees": {
			body:   []byte(feePageMillah),
			status: 200,
			final:  "https://j1.test/index.php/about/fees",
		},
	}}
	rep, err := RunOJSStage(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if rep.Resolved != 1 {
		t.Fatalf("Resolved = %d — mau 1", rep.Resolved)
	}
	msg, err := st.OjsError(1)
	if err != nil {
		t.Fatal(err)
	}
	if msg != "" {
		t.Errorf("ojs_error = %q — mau KOSONG (terminal sukses menghapus bukti lama)", msg)
	}
}
