package corpus

import (
	"path/filepath"
	"testing"
	"time"

	"sinta-scraper/internal/sinta"
	"sinta-scraper/internal/storage"
)

// ==== enrich_test.go — E1 (spec enrichment §E1 — 17 Des 2026): re-parse
// OFFLINE raw_crossref (dua route) → articles.published_date + deposited_date.
//
// RED: parseTanggalCrossref / RunEnrichStage belum ada → compile-fail = RED
// sah (TDD rules.md).
//
// Aturan (keputusan user 17 Des 2026):
//   - published: prioritas published-print → published-online → published →
//     issued (date-parts[0]); format YYYY-MM-DD | YYYY-MM | YYYY (year-only
//     = YYYY — keputusan user); nilai bulan/hari di luar 1..12/1..31 = tolak
//     (lanjut ke field berikut — tanpa tanggal bodong).
//   - deposited: created.date-time (Crossref = tanggal deposit; BUKAN
//     received_date — tanggal terima redaksi tak ada di sumber).
//   - langkah 2 (fallback, keputusan user): artikel tanpa cocokan DOI →
//     grup (jid,vol,iss) route select dgn tepat SATU tanggal unik dipakai;
//     grup campur → NULL.

// TestParseCrossrefTanggal — parser per item raw_crossref: dua route +
// guard format/prioritas.
func TestParseCrossrefTanggal(t *testing.T) {
	cas := []struct {
		nama, body, mauPub, mauDep string
	}{
		{"route lengkap — prioritas published-print", `{"DOI":"10.1/x",
			"published-print":{"date-parts":[[2024,5,1]]},
			"published-online":{"date-parts":[[2024,4,20]]},
			"published":{"date-parts":[[2024,4,20]]},
			"issued":{"date-parts":[[2024,5,1]]},
			"created":{"date-time":"2024-03-02T10:11:12Z"}}`,
			"2024-05-01", "2024-03-02"},
		{"route select — published saja, tanpa created", `{"volume":"9","issue":"1",
			"published":{"date-parts":[[2025,12,31]]}}`,
			"2025-12-31", ""},
		{"prioritas published-print > published-online", `{"DOI":"10.1/y",
			"published-print":{"date-parts":[[2024,1,2]]},
			"published-online":{"date-parts":[[2023,12,31]]}}`,
			"2024-01-02", ""},
		{"hanya issued", `{"DOI":"10.1/z","issued":{"date-parts":[[2023,7,15]]}}`,
			"2023-07-15", ""},
		{"year-only → YYYY (keputusan user 17 Des)", `{"issued":{"date-parts":[[2020]]}}`,
			"2020", ""},
		{"bulan YYYY-MM", `{"published":{"date-parts":[[2024,6]]}}`, "2024-06", ""},
		{"bulan bodong (13) → tolak, jatuh ke issued", `{"published":{"date-parts":[[2024,13,1]]},
			"issued":{"date-parts":[[2024,1,5]]}}`, "2024-01-05", ""},
		{"created rusak → deposited kosong (jujur)", `{"published":{"date-parts":[[2024,6,7]]},
			"created":{"date-time":"bukan-tanggal"}}`, "2024-06-07", ""},
		{"tanpa tanggal sama sekali", `{"DOI":"10.2/y"}`, "", ""},
		{"bukan JSON valid → kosong", `{"DOI":`, "", ""},
	}
	for _, c := range cas {
		pub, dep := parseTanggalCrossref([]byte(c.body))
		if pub != c.mauPub || dep != c.mauDep {
			t.Errorf("%s: published=%q deposited=%q — mau %q / %q",
				c.nama, pub, dep, c.mauPub, c.mauDep)
		}
	}
}

// TestFormatTanggalValid — verifikasi spek §E1(d): format selalu
// YYYY | YYYY-MM | YYYY-MM-DD (dan "" = NULL), tanpa komponen di luar rentang.
func TestFormatTanggalValid(t *testing.T) {
	bodies := []string{
		`{"published":{"date-parts":[[2024,5,1]]},"created":{"date-time":"2024-03-02T10:11:12Z"}}`,
		`{"published":{"date-parts":[[2024,6]]}}`,
		`{"issued":{"date-parts":[[2020]]}}`,
	}
	for _, b := range bodies {
		pub, dep := parseTanggalCrossref([]byte(b))
		for nama, v := range map[string]string{"published": pub, "deposited": dep} {
			switch len(v) {
			case 0, 4, 7, 10:
				// format diperbolehkan — cek digit/min panjang 7 & 10
			default:
				t.Fatalf("%s=%q panjang %d — bukan YYYY|YYYY-MM|YYYY-MM-DD", nama, v, len(v))
			}
			if len(v) == 7 || len(v) == 10 {
				if v[4] != '-' || (len(v) == 10 && v[7] != '-') {
					t.Errorf("%s=%q — tanda '-' di posisi salah", nama, v)
				}
			}
			for i, ch := range v {
				if i == 4 || i == 7 {
					continue
				}
				if ch < '0' || ch > '9' {
					t.Errorf("%s=%q — karakter non-digit %q", nama, v, string(ch))
				}
			}
		}
	}
}

// seedEnrichStage = 1 jurnal + 4 artikel uji (a1 ber-DOI · a2 grup unik ·
// a3 grup campur · a4 tanpa raw).
func seedEnrichStage(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "enrich.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertJournals([]sinta.Journal{{
		ID: 1, Name: "Jurnal Uji Stage Enrich", SintaRank: 1, SourcePage: 1,
	}}); err != nil {
		t.Fatalf("UpsertJournals: %v", err)
	}
	for _, a := range []storage.ArticleRow{
		{JournalID: 1, RecordID: "a1", Title: "Ber DOI", DOI: "10.1/a",
			ArticleURL: "http://j.test/a1", Language: storage.LanguageEN,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceCrossref, IsComplete: true},
		{JournalID: 1, RecordID: "a2", Title: "Grup Select Unik",
			VolumeNo: 9, IssueNo: 1,
			ArticleURL: "http://j.test/a2", Language: storage.LanguageID,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		{JournalID: 1, RecordID: "a3", Title: "Grup Select Campur",
			VolumeNo: 9, IssueNo: 3,
			ArticleURL: "http://j.test/a3", Language: storage.LanguageID,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
		{JournalID: 1, RecordID: "a4", Title: "Tanpa Raw Sama Sekali",
			VolumeNo: 9, IssueNo: 4,
			ArticleURL: "http://j.test/a4", Language: storage.LanguageID,
			KeywordsJSON: "[]", LicenseStatus: storage.LicenseUnknown,
			Source: storage.ArticleSourceOAI, IsComplete: true},
	} {
		if err := st.UpsertArticle(a); err != nil {
			t.Fatalf("UpsertArticle %q: %v", a.RecordID, err)
		}
	}
	return st
}

// TestRunEnrichStageTanggal — integrasi: 2 langkah aturan + grup campur →
// NULL + idempoten run ulang.
func TestRunEnrichStageTanggal(t *testing.T) {
	st := seedEnrichStage(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(24 * time.Hour)

	// raw route lengkap (DOI-keyed): 2 riwayat fetch — YANG TERBARU menang
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{{
		RecordID: "10.1/a",
		Body:     []byte(`{"DOI":"10.1/a","published":{"date-parts":[[2020,1,1]]}}`),
	}}, t0); err != nil {
		t.Fatalf("SaveRawCrossref lama: %v", err)
	}
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{{
		RecordID: "10.1/a",
		Body: []byte(`{"DOI":"10.1/a","published-online":{"date-parts":[[2024,4,20]]},
			"created":{"date-time":"2024-03-02T10:11:12Z"}}`),
	}}, t1); err != nil {
		t.Fatalf("SaveRawCrossref baru: %v", err)
	}
	// raw route select (URL#idx): iss1 = 2 tanggal sama (unik) · iss3 = campur
	if _, err := st.SaveRawCrossref(1, []storage.RawEntry{
		{RecordID: "https://api.crossref.org/journals/12345678/works?rows=1000&select=volume,issue,published#0",
			Body: []byte(`{"volume":"9","issue":"1","published":{"date-parts":[[2025,12,31]]}}`)},
		{RecordID: "https://api.crossref.org/journals/12345678/works?rows=1000&select=volume,issue,published#1",
			Body: []byte(`{"volume":"9","issue":"1","published":{"date-parts":[[2025,12,31]]}}`)},
		{RecordID: "https://api.crossref.org/journals/12345678/works?rows=1000&select=volume,issue,published#2",
			Body: []byte(`{"volume":"9","issue":"3","published":{"date-parts":[[2026,1,1]]}}`)},
		{RecordID: "https://api.crossref.org/journals/12345678/works?rows=1000&select=volume,issue,published#3",
			Body: []byte(`{"volume":"9","issue":"3","published":{"date-parts":[[2026,2,1]]}}`)},
	}, t1); err != nil {
		t.Fatalf("SaveRawCrossref select: %v", err)
	}

	rep, err := RunEnrichStage(st, t.Logf)
	if err != nil {
		t.Fatalf("RunEnrichStage: %v", err)
	}
	// 6 baris raw · 2 grup (iss1, iss3) · 1 unik · 4 target
	// update = a1 (doi) + a2 (grup unik) · published=2 · deposited=1 (a1 saja)
	if rep.RawCrossref != 6 || rep.GrupSelect != 2 || rep.GrupUnik != 1 ||
		rep.Target != 4 || rep.Updated != 2 ||
		rep.PublishedSet != 2 || rep.DepositedSet != 1 {
		t.Errorf("report = %+v — mau raw=6 grup=2 unik=1 target=4 update=2 published=2 deposited=1", rep)
	}

	cek := func(rid, mauPub, mauDep string) {
		t.Helper()
		gotPub, gotDep, err := st.ArticleTanggal(1, rid)
		if err != nil {
			t.Fatalf("baca %s: %v", rid, err)
		}
		if gotPub != mauPub || gotDep != mauDep {
			t.Errorf("%s = (%q,%q) — mau (%q,%q)", rid, gotPub, gotDep, mauPub, mauDep)
		}
	}
	cek("a1", "2024-04-20", "2024-03-02") // DOI-exact, riwayat terbaru menang
	cek("a2", "2025-12-31", "")           // grup select unik
	cek("a3", "", "")                     // grup campur → NULL jujur
	cek("a4", "", "")                     // tanpa raw → NULL jujur

	// idempoten: run ulang → report & nilai identik
	rep2, err := RunEnrichStage(st, t.Logf)
	if err != nil {
		t.Fatalf("RunEnrichStage ulang: %v", err)
	}
	if rep2 != rep {
		t.Errorf("run ulang berubah: %+v vs %+v", rep2, rep)
	}
	cek("a1", "2024-04-20", "2024-03-02")
	cek("a2", "2025-12-31", "")
}
