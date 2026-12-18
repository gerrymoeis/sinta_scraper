package ojs

import (
	"errors"
	"path/filepath"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== oaiprobe_test.go — S6b: probe-OAI-only utk oai_url kosong ====
//
// Keputusan user 18 Des 2026 (opsi B, setelah riset fakta): mekanisme isi
// journal_source_profile.oai_url TANPA menyentuh ojs_status/canonical/fees —
// HANYA fill-if-empty kolom oai_url (karantina #1: data valid tak boleh rusak).
// Target = canonical ADA + oai_url KOSONG (storage.OAITargets). Pola isi =
// tiru S6 stage.go:480-505: copy garuda_oai_url (0 GET) → GET
// {canonical}/oai?verb=Identify → 200 + <OAI-PMH → SetSourceOAI.

const oaiPMHBody = `<?xml version="1.0" encoding="UTF-8"?>
<OAI-PMH xmlns="http://www.openarchives.org/OAI/2.0/">
  <responseDate>2026-12-18T00:00:00Z</responseDate>
  <Identify><repositoryName>Jurnal</repositoryName></Identify>
</OAI-PMH>`

// seedProfil = baris jurnal + source_profile canonical (+ garuda_oai_url opsional).
func seedProfil(t *testing.T, st *storage.Store, id int64, canonical, garudaOAI string) {
	t.Helper()
	seedJournal(t, st, id, map[string]string{canonical: "ojs"}, "")
	if err := st.UpsertSourceProfile(storage.SourceProfile{
		JournalID: id, Platform: "ojs", Evidence: "test", Confidence: "high",
		CanonicalURL: canonical,
	}); err != nil {
		t.Fatalf("UpsertSourceProfile j%d: %v", id, err)
	}
	if garudaOAI != "" {
		// Baris enrichment disiapkan dulu (pola TestStageOjsOAI).
		if err := st.SetSubjectCanonical(id, ""); err != nil {
			t.Fatalf("siap enrichment j%d: %v", id, err)
		}
		if err := st.UpdateViewLinks(id, "", garudaOAI); err != nil {
			t.Fatalf("UpdateViewLinks j%d: %v", id, err)
		}
	}
}

// TestOAITargetsSaring — filter target: canonical-ada + oai_url-kosong SAJA.
// j2 (oai_url sudah terisi) & j3 (tanpa baris profile) tak boleh masuk —
// jadi probe tak pernah menyentuh baris yang sudah lengkap (fill-if-empty).
func TestOAITargetsSaring(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "oai.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	seedProfil(t, st, 1, "https://j1.test/index.php/j1", "") // layak probe
	seedProfil(t, st, 2, "https://j2.test/index.php/j2", "")
	if err := st.SetSourceOAI(2, "https://j2.test/oai"); err != nil {
		t.Fatalf("SetSourceOAI j2: %v", err)
	} // sudah terisi → BUKAN target
	seedJournal(t, st, 3, map[string]string{"https://j3.test/": "ojs"}, "") // tanpa profile → BUKAN target

	targets, err := st.OAITargets()
	if err != nil {
		t.Fatalf("OAITargets: %v", err)
	}
	if len(targets) != 1 || targets[0].ID != 1 {
		t.Errorf("targets = %+v — mau tepat [j1] (j2 terisi, j3 tanpa profile)", targets)
	}
}

// TestRunOAIProbeIsiDanJujur — run penuh: copy 0 GET · probe 200+PMH isi ·
// 404 biarkan kosong (jujur) · network → NetErr (rerun). HANYA kolom oai_url
// yang boleh berubah.
func TestRunOAIProbeIsiDanJujur(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "oai.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	seedProfil(t, st, 1, "https://j1.test/index.php/j1", "https://j1.test/oai") // copy garuda
	seedProfil(t, st, 2, "https://j2.test/index.php/j2", "")                   // probe sukses
	seedProfil(t, st, 3, "https://j3.test/index.php/j3", "")                   // probe 404 → kosong jujur
	seedProfil(t, st, 4, "https://j4.test/index.php/j4", "")                   // probe network → rerun

	g := &fakeGetter{responses: map[string]fakeResp{
		// j1 TAK boleh di-GET (copy garuda_oai_url — asal tak ada di map pun
		// aman, tapi hits dipakai utk bukti 0 GET di bawah).
		"https://j2.test/index.php/j2/oai?verb=Identify": {
			body: []byte(oaiPMHBody), status: 200,
			final: "https://j2.test/index.php/j2/oai?verb=Identify",
		},
		// j3: tak ada di map → default 404 jujur (fakeGetter).
		"https://j4.test/index.php/j4/oai?verb=Identify": {
			status: 0, err: errors.New("network down"),
		},
	}}

	rep, err := RunOAIProbe(st, StageConfig{Client: g, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOAIProbe: %v", err)
	}
	// Ringkasan kategori.
	if rep.Target != 4 || rep.Copied != 1 || rep.Filled != 1 ||
		rep.NoOAI != 1 || rep.NetErr != 1 {
		t.Errorf("target/copied/filled/no_oai/net = %d/%d/%d/%d/%d — mau 4/1/1/1/1",
			rep.Target, rep.Copied, rep.Filled, rep.NoOAI, rep.NetErr)
	}
	if rep.Verified {
		t.Errorf("Verified=true: %s — mau false (net_err=1 = network gagal → rerun wajib, pola stage)",
			rep.VerifyMsg)
	}
	// Efek kolom: HANYA oai_url j1 (copy) & j2 (probe) terisi.
	if oai, _ := st.GetSourceOAI(1); oai != "https://j1.test/oai" {
		t.Errorf("j1 oai_url=%q — mau salinan persis garuda_oai_url", oai)
	}
	if oai, _ := st.GetSourceOAI(2); oai != "https://j2.test/index.php/j2/oai" {
		t.Errorf("j2 oai_url=%q — mau hasil probe {canonical}/oai", oai)
	}
	if oai, _ := st.GetSourceOAI(3); oai != "" {
		t.Errorf("j3 oai_url=%q — mau kosong (404 = jujur tak ada OAI)", oai)
	}
	if oai, _ := st.GetSourceOAI(4); oai != "" {
		t.Errorf("j4 oai_url=%q — mau kosong (network → rerun)", oai)
	}
	// GET: j1 nol (copy), j2 1×, j3 1× (404 final), j4 2× (retry transien).
	if n := g.hits["https://j1.test/index.php/j1/oai?verb=Identify"]; n != 0 {
		t.Errorf("j1 GET /oai = %d — mau 0 (copy garuda, tanpa probe)", n)
	}
	if n := g.hits["https://j2.test/index.php/j2/oai?verb=Identify"]; n != 1 {
		t.Errorf("j2 GET = %d — mau 1 (200 final, tanpa retry)", n)
	}
	if n := g.hits["https://j3.test/index.php/j3/oai?verb=Identify"]; n != 1 {
		t.Errorf("j3 GET = %d — mau 1 (404 final, tanpa retry)", n)
	}
	if n := g.hits["https://j4.test/index.php/j4/oai?verb=Identify"]; n != 2 {
		t.Errorf("j4 GET = %d — mau 2 (retry 1× transien lalu tetap status-0)", n)
	}
	// Karantina #1: ojs_status & canonical tak tersentuh.
	if st2, _, err := st.OjsStatus(2); err != nil || st2 == "" {
		t.Errorf("ojs_status j2=%q err=%v — probe tak boleh mengubahnya", st2, err)
	}
}
