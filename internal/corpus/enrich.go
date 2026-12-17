package corpus

// ==== enrich.go — stage enrich E1 (spec enrichment §E1 — 17 Des 2026) ====
//
// Re-parse OFFLINE raw_crossref → articles.published_date +
// articles.deposited_date. TANPA GET (D97: raw = bahan jaring pengaman;
// jaringan nol — E3/E4 yang re-fetch). Menambah kolom, bukan baris:
// 38.872 artikel tetap.
//
// DUA ROUTE raw_crossref (fakta probe 17 Des 2026 — 208.505 baris):
//   - route works penuh (apimerge/corpus, TANPA select): record_id = DOI,
//     body 29–32 field (created, published-print/online, link, reference…);
//   - route select (volume stage): record_id = reqURL#idx, body cuma
//     {volume, issue, published} — TANPA DOI.
//
// ATURAN JOIN (keputusan user 17 Des 2026 — 2 pertanyaan terjawab):
//  1. DOI-exact: record_id raw = DOI artikel → tanggalnya; riwayat fetch
//     TERBARU menang (append-only raw). Cakupan 59,6% (23.159/38.872).
//  2. fallback grup unik: artikel tanpa cocokan DOI → grup (jid,vol,iss)
//     dari route select dgn TEPAT SATU tanggal unik di seluruh item-nya →
//     pakai; grup campur → NULL (jujur). Uji silang 6.970 artikel dgn
//     kedua jalur: 99,80% cocok persis. Total cakupan 72,8% (28.305).

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sinta-scraper/internal/storage"
)

// parseTanggalCrossref = 1 baris body raw_crossref → (published, deposited).
// "" = sumber tak punya / nilai tak valid (jujur — TANPA tanggal bodong).
// published: prioritas published-print → published-online → published →
// issued (date-parts[0]). deposited: created.date-time (Crossref = tanggal
// deposit; received_date TIDAK dibuat — tanggal terima redaksi tak ada).
func parseTanggalCrossref(body []byte) (published, deposited string) {
	var it struct {
		PublishedPrint struct {
			DateParts [][]int `json:"date-parts"`
		} `json:"published-print"`
		PublishedOnline struct {
			DateParts [][]int `json:"date-parts"`
		} `json:"published-online"`
		Published struct {
			DateParts [][]int `json:"date-parts"`
		} `json:"published"`
		Issued struct {
			DateParts [][]int `json:"date-parts"`
		} `json:"issued"`
		Created struct {
			DateTime string `json:"date-time"`
		} `json:"created"`
	}
	if err := json.Unmarshal(body, &it); err != nil {
		return "", "" // body bukan JSON / tipe field menyimpang → jujur kosong
	}
	for _, dp := range [][][]int{
		it.PublishedPrint.DateParts,
		it.PublishedOnline.DateParts,
		it.Published.DateParts,
		it.Issued.DateParts,
	} {
		if s := tanggalParts(dp); s != "" {
			published = s
			break // field prioritas pertama yang VALID menang
		}
	}
	deposited = tanggalRFC3339(it.Created.DateTime)
	return published, deposited
}

// tanggalParts = date-parts[0] → "YYYY" | "YYYY-MM" | "YYYY-MM-DD".
// Keputusan user 17 Des 2026: year-only (19 baris) = format YYYY (jujur dgn
// data apa adanya). Komponen di luar rentang (bulan 1..12, hari 1..31,
// tahun 1000..9999) → "" — DITOLAK, lanjut ke field prioritas berikut
// (bukan tanggal 00/13 yang dibuat-buat).
func tanggalParts(dp [][]int) string {
	if len(dp) == 0 || len(dp[0]) == 0 {
		return ""
	}
	p := dp[0]
	if p[0] < 1000 || p[0] > 9999 {
		return ""
	}
	s := fmt.Sprintf("%04d", p[0])
	if len(p) == 1 {
		return s
	}
	if p[1] < 1 || p[1] > 12 {
		return ""
	}
	s += fmt.Sprintf("-%02d", p[1])
	if len(p) == 2 {
		return s
	}
	if p[2] < 1 || p[2] > 31 {
		return ""
	}
	return s + fmt.Sprintf("-%02d", p[2])
}

// tanggalRFC3339 = created.date-time Crossref → "YYYY-MM-DD" (dikonversi
// UTC — deposit Crossref selalu Z; offset lain tetap deterministik). Gagal
// parse → "" (jujur, bukan tebakan).
func tanggalRFC3339(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

// angkaDariRaw = field volume/issue JSON route select → digit murni.
// Crossref kirim string ("9") atau angka (9); "Vol. 9" → "9" (buang non-digit
// — konsisten dgn normalisasi verifikasi 17 Des). Tanpa digit → "" (tak
// bisa dicocokkan — jujur, grup tak terbentuk).
func angkaDariRaw(r json.RawMessage) string {
	if len(r) == 0 {
		return ""
	}
	var b strings.Builder
	for _, ch := range strings.Trim(string(r), `"`) {
		if ch >= '0' && ch <= '9' {
			b.WriteRune(ch)
		}
	}
	return b.String()
}

// ==== E2 (spec enrichment §E2 — 17 Des 2026): pdf_url ==== //

// rxOAIField = dc:identifier / dc:field relation — isi elemen teks (Go
// regexp RE2 TANPA backreference → pasangan ditulis eksplisit kiri-kanan).
var rxOAIField = regexp.MustCompile(
	`(?i)<dc:(?:identifier|relation)[^>]*>([^<]*)</dc:(?:identifier|relation)>`)

// rxURLKandidat = kandidat URL http(s) di dalam satu nilai field OAI.
var rxURLKandidat = regexp.MustCompile(`https?://[^\s"'<>]+`)

// validHTTPURL = string BENAR-BENAR URL http(s) dgn host (bukan substring
// buta — spek §E2.1: "verifikasi sendiri apakah benar URL"). Tolak juga URL
// cacat hasil deposit: CR/LF mentah MAUPUN ter-escape %0d/%0a (fakta verif
// 17 Des 2026: 1 link Crossref memuat "%0A" + URL kedua menempel — bukan
// URL yang bisa dipakai, lebih jujur NULL).
func validHTTPURL(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "\r\n\t") {
		return false
	}
	ls := strings.ToLower(s)
	if strings.Contains(ls, "%0d") || strings.Contains(ls, "%0a") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// parsePDFCrossref = 1 baris body raw_crossref route lengkap → URL PDF dari
// link[] dgn content-type = application/pdf (case-insensitive) pertama yang
// VALID. HTML dgn kata "pdf" di URL → TOLAK (filter konten, bukan substring);
// "" = sumber tak punya PDF (jujur). Route select (tanpa link) → "".
func parsePDFCrossref(body []byte) string {
	var it struct {
		Link []struct {
			URL         string `json:"URL"`
			ContentType string `json:"content-type"`
		} `json:"link"`
	}
	if err := json.Unmarshal(body, &it); err != nil {
		return "" // body bukan JSON → jujur kosong
	}
	for _, l := range it.Link {
		if !strings.EqualFold(strings.TrimSpace(l.ContentType), "application/pdf") {
			continue // bukan PDF menurut Crossref → tolak
		}
		u := strings.TrimSpace(l.URL)
		if validHTTPURL(u) {
			return u
		}
	}
	return ""
}

// parsePDFOAI = 1 baris body raw_oai → URL PDF dari dc:identifier /
// dc:relation: kandidat harus URL http(s) valid + mengandung ".pdf" (case-
// insensitive). <dc:format>application/pdf</dc:format> TIDAK dihitung —
// fakta probe 17 Des 2026: pola "87% pdf" = elemen format BUKAN URL.
// Trailing baca (koma/titik/ kurung) dipangkas. "" = tak ada (jujur).
func parsePDFOAI(body []byte) string {
	for _, m := range rxOAIField.FindAllSubmatch(body, -1) {
		val := string(m[1])
		for _, c := range rxURLKandidat.FindAllString(val, -1) {
			u := strings.TrimRight(strings.TrimSpace(c), ".,;)]}'\"")
			if strings.Contains(strings.ToLower(u), ".pdf") && validHTTPURL(u) {
				return u
			}
		}
	}
	return ""
}

// PDFReport = ringkasan jujur stage enrich E2 (log [RINGKASAN] main.go).
type PDFReport struct {
	RawCrossref int // baris raw_crossref ter-scan (semua jurnal)
	RawOAI      int // baris raw_oai ter-scan
	Target      int // artikel diuji
	Updated     int // artikel ditulis (pdf_url non-NULL)
	CrossrefSet int // terisi via Crossref link[] (prioritas ①)
	OaiSet      int // terisi via OAI fallback (prioritas ②)
	DecodeGagal int // body raw gagal decode (dilewati — jujur)
}

// RunEnrichPDFStage = E2 offline: re-parse raw_crossref + raw_oai →
// articles.pdf_url. Idempoten: rerun report & nilai identik (stateless —
// raw tak pernah ditulis; article_url TAK disentuh).
func RunEnrichPDFStage(st *storage.Store, logf func(string, ...any)) (PDFReport, error) {
	var rep PDFReport

	type ent struct {
		fetchedAt string
		pdf       string
	}

	// ── langkah ①: Crossref link[] per DOI (riwayat terbaru menang) ──
	perDOI := map[string]ent{}
	gagalCR, err := st.ScanRawCrossref(func(jid int64, rid, ts string, body []byte) error {
		rep.RawCrossref++
		if strings.HasPrefix(rid, "http") {
			return nil // route select: body tanpa link — dilewati
		}
		pdf := parsePDFCrossref(body)
		k := strings.ToLower(strings.TrimSpace(rid))
		if lama, ada := perDOI[k]; !ada || ts > lama.fetchedAt {
			perDOI[k] = ent{ts, pdf} // append-only raw: TERBARU menang
		}
		return nil
	})
	rep.DecodeGagal += gagalCR
	if err != nil {
		return rep, fmt.Errorf("scan raw_crossref: %w", err)
	}

	// ── langkah ②: OAI URL .pdf per (jid, record_id) ──
	// HANYA baris dgn PDF yang disimpan (re-fetch OAI = metadata sama;
	// hemat memori: ~48 rb entri dgn .pdf vs 671 rb baris penuh). Antar
	// baris berebut kunci → fetched_at TERBARU menang.
	type oaiKey struct {
		jid int64
		rid string
	}
	perOAI := map[oaiKey]ent{}
	gagalOAI, err := st.ScanRawOAI(func(jid int64, rid, ts string, body []byte) error {
		rep.RawOAI++
		pdf := parsePDFOAI(body)
		if pdf == "" {
			return nil // tanpa URL .pdf → tak disimpan (jujur)
		}
		k := oaiKey{jid, rid}
		if lama, ada := perOAI[k]; !ada || ts > lama.fetchedAt {
			perOAI[k] = ent{ts, pdf}
		}
		return nil
	})
	rep.DecodeGagal += gagalOAI
	if err != nil {
		return rep, fmt.Errorf("scan raw_oai: %w", err)
	}
	if logf != nil {
		logf("[enrich-pdf] raw_crossref=%d (+decode gagal %d) · raw_oai=%d (+%d) · DOI dgn kandidat PDF=%d · OAI kunci PDF=%d",
			rep.RawCrossref, gagalCR, rep.RawOAI, gagalOAI, len(perDOI), len(perOAI))
	}

	// ── kandidat per artikel: Crossref → fallback OAI ──
	targets, err := st.EnrichTargets()
	if err != nil {
		return rep, fmt.Errorf("baca articles: %w", err)
	}
	rep.Target = len(targets)

	up := make([]storage.ArticlePDFUpdate, 0, len(targets))
	for _, a := range targets {
		pdf := ""
		via := ""
		if a.DOI != "" {
			if e, ok := perDOI[strings.ToLower(strings.TrimSpace(a.DOI))]; ok && e.pdf != "" {
				pdf, via = e.pdf, "crossref"
			}
		}
		if pdf == "" {
			if e, ok := perOAI[oaiKey{a.JournalID, a.RecordID}]; ok {
				pdf, via = e.pdf, "oai"
			}
		}
		// TULIS PENUH (bukan skip-kosong): re-parse deterministik dari raw
		// yang sama → hasil identik tiap run; menulis NULL utk yang kosong
		// membuat stage SELF-HEALING bila parser diperbaiki (nilai basi dari
		// versi lama ikut dibersihkan — fakta verif 17 Des 2026: 1 baris
		// cacat %0A). Idempoten tetap terjaga (nilai sama ditulis ulang).
		up = append(up, storage.ArticlePDFUpdate{
			JournalID: a.JournalID, RecordID: a.RecordID, PDFURL: pdf,
		})
		if pdf != "" {
			rep.Updated++
			if via == "crossref" {
				rep.CrossrefSet++
			} else {
				rep.OaiSet++
			}
		}
	}

	n, err := st.UpdateArticlePDFs(up)
	if err != nil {
		return rep, fmt.Errorf("tulis pdf_url: %w", err)
	}
	if logf != nil {
		logf("[enrich-pdf] target=%d rows_disentuh=%d terisi=%d crossref=%d oai=%d (NULL=%d jujur)",
			rep.Target, n, rep.Updated, rep.CrossrefSet, rep.OaiSet,
			rep.Target-rep.Updated)
	}
	return rep, nil
}

// EnrichReport = ringkasan jujur stage enrich (log [RINGKASAN] main.go).
type EnrichReport struct {
	RawCrossref  int // baris raw_crossref ter-scan (semua jurnal)
	GrupSelect   int // grup (jid,vol,iss) terbentuk dari route select
	GrupUnik     int // grup dgn tepat SATU tanggal unik (layak pakai)
	Target       int // artikel diuji
	Updated      int // artikel ditulis (≥1 kolom non-NULL)
	PublishedSet int // articles.published_date terisi
	DepositedSet int // articles.deposited_date terisi
	DecodeGagal  int // body raw gagal decode (dilewati — jujur)
}

// RunEnrichStage = E1 offline: re-parse raw_crossref → 2 kolom tanggal.
// Idempoten: rerun menghasilkan nilai & report identik (stateless — bahan
// raw tak pernah ditulis).
func RunEnrichStage(st *storage.Store, logf func(string, ...any)) (EnrichReport, error) {
	var rep EnrichReport

	// ── scan sekali: akumulator langkah 1 (DOI) + langkah 2 (grup) ──
	type tgl struct {
		fetchedAt string
		pub, dep  string
	}
	perDOI := map[string]tgl{}
	type grupKey struct {
		jid      int64
		vol, iss string
	}
	perGrup := map[grupKey][]string{}

	gagal, err := st.ScanRawCrossref(func(jid int64, rid, ts string, body []byte) error {
		rep.RawCrossref++
		if strings.HasPrefix(rid, "http") {
			// route select (record_id = reqURL#idx, fakta probe: SEMUA baris
			// http = route select) → kelompokkan tanggal per (jid,vol,iss).
			var it struct {
				Volume    json.RawMessage `json:"volume"`
				Issue     json.RawMessage `json:"issue"`
				Published struct {
					DateParts [][]int `json:"date-parts"`
				} `json:"published"`
			}
			if err := json.Unmarshal(body, &it); err != nil {
				return nil // body aneh → lewati (tak dihitung sbg grup)
			}
			vol, iss := angkaDariRaw(it.Volume), angkaDariRaw(it.Issue)
			s := tanggalParts(it.Published.DateParts)
			if vol == "" || iss == "" || s == "" {
				return nil // tanpa kunci/tanggal → jujur dilewati
			}
			k := grupKey{jid, vol, iss}
			perGrup[k] = append(perGrup[k], s)
			return nil
		}
		// route lengkap: record_id = DOI → tanggal per artikel
		pub, dep := parseTanggalCrossref(body)
		k := strings.ToLower(strings.TrimSpace(rid))
		if lama, ada := perDOI[k]; !ada || ts > lama.fetchedAt {
			perDOI[k] = tgl{ts, pub, dep} // append-only raw: TERBARU menang
		}
		return nil
	})
	rep.DecodeGagal = gagal
	if err != nil {
		return rep, fmt.Errorf("scan raw_crossref: %w", err)
	}
	if logf != nil {
		logf("[enrich] raw_crossref=%d ter-scan · decode gagal=%d · DOI unik=%d · grup select=%d",
			rep.RawCrossref, rep.DecodeGagal, len(perDOI), len(perGrup))
	}

	// ── grup unik: TEPAT satu tanggal berbeda di seluruh item issue ──
	unik := map[grupKey]string{}
	rep.GrupSelect = len(perGrup)
	for k, tgl := range perGrup {
		sama := true
		for _, s := range tgl[1:] {
			if s != tgl[0] {
				sama = false
				break
			}
		}
		if sama {
			rep.GrupUnik++
			unik[k] = tgl[0]
		}
	}

	// ── kandidat per artikel: langkah 1 (DOI) dulu, fallback langkah 2 ──
	targets, err := st.EnrichTargets()
	if err != nil {
		return rep, fmt.Errorf("baca articles: %w", err)
	}
	rep.Target = len(targets)

	up := make([]storage.ArticleDateUpdate, 0, len(targets)/2)
	for _, a := range targets {
		pub, dep := "", ""
		if a.DOI != "" {
			if t, ok := perDOI[strings.ToLower(strings.TrimSpace(a.DOI))]; ok {
				pub, dep = t.pub, t.dep
			}
		}
		if pub == "" && a.VolumeNo.Valid && a.IssueNo.Valid {
			k := grupKey{a.JournalID,
				strconv.FormatInt(a.VolumeNo.Int64, 10),
				strconv.FormatInt(a.IssueNo.Int64, 10)}
			if s, ok := unik[k]; ok {
				pub = s // grup unik — konsensus issue (uji silang 99,80%)
			}
		}
		if pub == "" && dep == "" {
			continue // keduanya kosong → artikel tetap NULL (jujur, nol tulis)
		}
		up = append(up, storage.ArticleDateUpdate{
			JournalID: a.JournalID, RecordID: a.RecordID,
			Published: pub, Deposited: dep,
		})
		if pub != "" {
			rep.PublishedSet++
		}
		if dep != "" {
			rep.DepositedSet++
		}
	}

	n, err := st.UpdateArticleDates(up)
	if err != nil {
		return rep, fmt.Errorf("tulis tanggal: %w", err)
	}
	rep.Updated = int(n)
	if logf != nil {
		logf("[enrich] target=%d update=%d published=%d deposited=%d (grup unik=%d/%d)",
			rep.Target, rep.Updated, rep.PublishedSet, rep.DepositedSet,
			rep.GrupUnik, rep.GrupSelect)
	}
	return rep, nil
}
