package storage

// ==== oai_partial_test.go — kolom journals.oai_partial (doc 46, approve user) ====
//
// Kontrak: NULL = tak diukur (jalur API-merge/skip/tanpa OAI — jujur);
// 0 = OAI terukur LENGKAP; 1 = OAI terukur DEFISIT (unik < total server —
// sinyal R1/R2/R3; penyebab per jurnal di log, F1). CorpusTargets membawa
// dua bool (Measured + Partial); SetOAIPartial menulis saat OAI sukses.
// Migrasi ALTER idempoten (Open 2× = tanpa error, nilai tetap).

import (
	"path/filepath"
	"sinta-scraper/internal/sinta"
	"testing"
)

// TestSetOAIPartialDanBaca — tulis + baca + idempotensi Open ulang.
func TestSetOAIPartialDanBaca(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oai.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	js := []sinta.Journal{
		{ID: 1, Name: "J1", SintaRank: 1, SourcePage: 1},
		{ID: 2, Name: "J2", SintaRank: 1, SourcePage: 1},
	}
	if _, err := st.UpsertJournals(js); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}

	byID := func() map[int64]CorpusTarget {
		t.Helper()
		ts, err := st.CorpusTargets([]int{1})
		if err != nil {
			t.Fatalf("CorpusTargets: %v", err)
		}
		m := map[int64]CorpusTarget{}
		for _, x := range ts {
			m[x.ID] = x
		}
		return m
	}

	// Awal: keduanya tak pernah diukur → Measured=false (NULL).
	m := byID()
	if m[1].OAIMeasured || m[1].OAIPartial || m[2].OAIMeasured {
		t.Errorf("awal j1(jm,jp)/j2(jm) = %v/%v/%v — mau false/false/false (NULL)",
			m[1].OAIMeasured, m[1].OAIPartial, m[2].OAIMeasured)
	}

	// Tulis defisit (partial=true) → Measured=true, Partial=true.
	if err := st.SetOAIPartial(1, true); err != nil {
		t.Fatalf("SetOAIPartial(1,true): %v", err)
	}
	m = byID()
	if !m[1].OAIMeasured || !m[1].OAIPartial {
		t.Errorf("j1 set defisit (jm,jp) = %v/%v — mau true/true", m[1].OAIMeasured, m[1].OAIPartial)
	}
	if m[2].OAIMeasured {
		t.Error("j2 belum disentuh — harus tetap tak terukur (NULL)")
	}

	// Timpa j1 jadi lengkap (partial=false) → Measured tetap true.
	if err := st.SetOAIPartial(1, false); err != nil {
		t.Fatalf("SetOAIPartial(1,false): %v", err)
	}
	m = byID()
	if !m[1].OAIMeasured || m[1].OAIPartial {
		t.Errorf("j1 set lengkap (jm,jp) = %v/%v — mau true/false", m[1].OAIMeasured, m[1].OAIPartial)
	}

	// j2 defisit.
	if err := st.SetOAIPartial(2, true); err != nil {
		t.Fatalf("SetOAIPartial(2,true): %v", err)
	}
	if m2 := byID(); !m2[2].OAIMeasured || !m2[2].OAIPartial {
		t.Errorf("j2 (jm,jp) = %v/%v — mau true/true", m2[2].OAIMeasured, m2[2].OAIPartial)
	}

	// Idempotensi: Close → Open lagi (migrasi ALTER jalan lagi → skip) +
	// nilai bertahan.
	st.Close()
	st2, err := Open(path)
	if err != nil {
		t.Fatalf("Open ke-2 (idempotensi): %v", err)
	}
	defer st2.Close()
	ts, err := st2.CorpusTargets([]int{1})
	if err != nil {
		t.Fatalf("CorpusTargets ke-2: %v", err)
	}
	seen := map[int64]CorpusTarget{}
	for _, x := range ts {
		seen[x.ID] = x
	}
	if !seen[1].OAIMeasured || seen[1].OAIPartial || !seen[2].OAIMeasured || !seen[2].OAIPartial {
		t.Errorf("setelah Open ulang: j1=%v/%v j2=%v/%v — mau false/true + true/true bertahan",
			seen[1].OAIMeasured, seen[1].OAIPartial, seen[2].OAIMeasured, seen[2].OAIPartial)
	}
}
