package corpus

// ==== orcid.go — stage O1 (spec enrichment §1(b) — approve user 19 Des 2026) ====
//
// Isi article_authors.orcid FILL-IF-EMPTY dari author[] body crossref_works_raw
// (bahan E3 — OFFLINE, NOL GET; D97: raw = bahan). Matching = OPSI B (user
// 19 Des): whole-group + normalisasi koma — storage.UpdateAuthorOrcids.
// Riset 19 Des: 18.455 body dgn ORCID · ekor manfaat = 48.145 baris /
// +5.909 artikel bila match (terukur offline sebelum kode ditulis).
//
// Idempoten: fill-if-empty → run ulang nol baris baru, data identik.

import (
	"encoding/json"
	"fmt"

	"sinta-scraper/internal/storage"
)

// parseAuthorMeta = 1 body works/{doi} → (names, orcids) SEJAJAR — SATU loop
// crAuthorMeta (penulis tanpa nama dilewati di KEDUA array — aliran alignment;
// ORCID strip prefix https://orcid.org/). Body bukan JSON → nol (jujur).
func parseAuthorMeta(body []byte) (names, orcids []string) {
	var env struct {
		Message struct {
			Author []crAuthor `json:"author"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, nil // body rusak → jujur nol
	}
	n, _, o := crAuthorMeta(env.Message.Author)
	return n, o
}

// OrcidReport = ringkasan jujur stage (log [RINGKASAN] main.go).
type OrcidReport struct {
	RawOK        int // baris crossref_works_raw status 200 ter-scan
	RawSkip      int // non-200 / tanpa body (jujur — dilaporkan)
	TanpaPenulis int // author[] kosong / tanpa nama sama sekali
	TanpaORCID   int // penulis ada, NOL ORCID di sumber
	Artikel      int // artikel pemilik DOI dpt diproses
	Cocok        int // artikel dgn ≥1 grup source nama-cock
	ArtikelIsi   int // artikel dgn ≥1 orcid BARU terisi
	Isi          int // baris orcid baru terisi
	NolBaru      int // grup cocok tapi nol baris baru (sudah penuh semua)
	TanpaArtikel int // bahan utk DOI tanpa artikel pemilik
	DecodeGagal  int // body gzip gagal decode (dilewati)
}

// RunOrcidStage = O1 offline: scan crossref_works_raw → parse author[] →
// fill-if-empty article_authors.orcid (opsi B).
//
// ANTI-DEADLOCK (pola E4 — fakta debug 17 Des): DB SetMaxOpenConns(1) →
// query DILARANG di dalam callback scan (rows terbuka menahan koneksi
// tunggal → menggantung). Fase 1 = scan & parse ke memori (tutup rows);
// fase 2 = baru query/tulis per artikel.
func RunOrcidStage(st *storage.Store, logf func(string, ...any)) (OrcidReport, error) {
	var rep OrcidReport

	type bahan struct {
		doi    string
		names  []string
		orcids []string
	}
	var list []bahan

	gagal, err := st.ScanCrossrefWorksRaw(func(doi string, status int, body []byte) error {
		if status != 200 || len(body) == 0 {
			rep.RawSkip++ // 404 / error / tanpa body → jujur dilewati
			return nil
		}
		rep.RawOK++
		names, orcids := parseAuthorMeta(body)
		if len(names) == 0 {
			rep.TanpaPenulis++ // author[] kosong / tanpa nama
			return nil
		}
		ada := false
		for _, o := range orcids {
			if o != "" {
				ada = true
				break
			}
		}
		if !ada {
			rep.TanpaORCID++ // penulis ada, sumber tanpa ORCID
			return nil
		}
		list = append(list, bahan{doi: doi, names: names, orcids: orcids})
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
		for _, a := range arts {
			isi, cocok, err := st.UpdateAuthorOrcids(a.JournalID, a.RecordID,
				b.names, b.orcids)
			if err != nil {
				return rep, fmt.Errorf("isi orcid j%d %s: %w",
					a.JournalID, a.RecordID, err)
			}
			rep.Artikel++
			if cocok {
				rep.Cocok++
			}
			if isi > 0 {
				rep.ArtikelIsi++
				rep.Isi += int(isi)
			} else if cocok {
				rep.NolBaru++ // grup cocok tapi semua sudah terisi (fill-if-empty)
			}
		}
	}
	if logf != nil {
		logf("[orcid] raw200=%d skip=%d tanpa_penulis=%d tanpa_orcid=%d artikel=%d cocok=%d isi_artikel=%d isi_baris=%d nol_baru=%d tanpa_artikel=%d decode_gagal=%d",
			rep.RawOK, rep.RawSkip, rep.TanpaPenulis, rep.TanpaORCID,
			rep.Artikel, rep.Cocok, rep.ArtikelIsi, rep.Isi, rep.NolBaru,
			rep.TanpaArtikel, rep.DecodeGagal)
	}
	return rep, nil
}
