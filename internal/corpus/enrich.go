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
