package corpus

// ==== refs.go — stage refs E4 (spec enrichment §E4 — 17 Des 2026) ====
//
// Re-parse OFFLINE crossref_works_raw (bahan fetch E3 — TANPA GET kedua)
// → message.reference[] → article_references (tutup-ulis per artikel,
// provenance source=crossref per baris). Fallback OpenAlex menyusul —
// keputusan skala (resolve metadata vs ID mentah) ditanyakan dgn fakta
// setelah run E3 selesai (spek: butir paling mahal — boleh ditunda).
//
// Idempoten (spek E4.3): run ulang → jumlah baris IDENTIK.

import (
	"encoding/json"
	"fmt"

	"sinta-scraper/internal/storage"
)

// parseReferences = 1 body works/{doi} → daftar RefRow (index ASLI dipertahankan
// walau elemen kosong total dilewati — bukti posisi jujur). reference[] kosong/
// tanpa key/bukan JSON → nol baris (jujur).
func parseReferences(body []byte) []storage.RefRow {
	var env struct {
		Message struct {
			Reference []struct {
				DOI          string `json:"DOI"`
				ArticleTitle string `json:"article-title"`
				Author       string `json:"author"`
				Year         string `json:"year"`
				Unstructured string `json:"unstructured"`
			} `json:"reference"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil // body bukan JSON → jujur nol
	}
	var out []storage.RefRow
	for i, r := range env.Message.Reference {
		row := storage.RefRow{
			RefIndex:     int64(i), // posisi ASLI di array sumber
			Unstructured: r.Unstructured,
			DOI:          r.DOI,
			Author:       r.Author,
			Year:         r.Year,
			Title:        r.ArticleTitle,
		}
		if row.Unstructured == "" && row.DOI == "" && row.Author == "" &&
			row.Year == "" && row.Title == "" {
			continue // elemen kosong total → dilewati (tak jadi baris bodong)
		}
		out = append(out, row)
	}
	return out
}

// RefsReport = ringkasan jujur stage (log [RINGKASAN] main.go).
type RefsReport struct {
	RawOK        int // baris crossref_works_raw status 200 ter-scan
	RawSkip      int // baris non-200 (404/error — dilaporkan, bukan disembunyikan)
	ArtikelBahan int // artikel dpt bahan (DOI dpt di-match dgn artikel)
	ArtikelRefs  int // artikel dgn ≥1 rujukan setelah parse
	Baris        int // baris article_references ditulis
	TanpaArtikel int // bahan utk DOI tanpa artikel (jujur — dilewati)
	DecodeGagal  int // body gzip gagal decode (dilewati)
}

// RunRefsStage = E4 offline: scan crossref_works_raw → parse reference[] →
// tutup-ulis article_references. Idempoten: rerun report & jumlah identik.
//
// ANTI-DEADLOCK (fakta debug 17 Des): DB SetMaxOpenConns(1) → query DILARANG
// di dalam callback scan (rows terbuka menahan koneksi tunggal → menggantung
// selamanya, pola sama dgn probe EXISTS korrelatif). Fase 1 = scan & parse
// ke memori (tutup rows); fase 2 = baru query/tulis per artikel.
func RunRefsStage(st *storage.Store, logf func(string, ...any)) (RefsReport, error) {
	var rep RefsReport

	type bahan struct {
		doi  string
		refs []storage.RefRow
	}
	var list []bahan

	gagal, err := st.ScanCrossrefWorksRaw(func(doi string, status int, body []byte) error {
		if status != 200 || len(body) == 0 {
			rep.RawSkip++ // 404 / error / tanpa body → jujur dilewati
			return nil
		}
		rep.RawOK++
		list = append(list, bahan{doi: doi, refs: parseReferences(body)})
		return nil
	})
	rep.DecodeGagal = gagal
	if err != nil {
		return rep, fmt.Errorf("scan crossref_works_raw: %w", err)
	}

	// fase 2 (scan SELESI — rows tertutup, koneksi bebas)
	for _, b := range list {
		arts, err := st.ArtikelByDOI(b.doi)
		if err != nil {
			return rep, fmt.Errorf("artikel utk %s: %w", b.doi, err)
		}
		if len(arts) == 0 {
			rep.TanpaArtikel++ // bahan sah tapi korpus tak punya artikelnya
			continue
		}
		rep.ArtikelBahan++
		for _, a := range arts {
			n, err := st.ReplaceArticleRefs(a.JournalID, a.RecordID,
				storage.SourceCrossref, b.refs)
			if err != nil {
				return rep, fmt.Errorf("tulis ref j%d %s: %w", a.JournalID, a.RecordID, err)
			}
			rep.Baris += int(n)
			if n > 0 {
				rep.ArtikelRefs++
			}
		}
	}
	if logf != nil {
		logf("[refs] raw200=%d skip=%d bahan=%d artikel_dgn_refs=%d baris=%d tanpa_artikel=%d decode_gagal=%d",
			rep.RawOK, rep.RawSkip, rep.ArtikelBahan, rep.ArtikelRefs,
			rep.Baris, rep.TanpaArtikel, rep.DecodeGagal)
	}
	return rep, nil
}
