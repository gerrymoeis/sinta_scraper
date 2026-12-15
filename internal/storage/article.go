package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Fungsi stage `corpus` (doc 43 §5 — spec di-approve user 14 Okt):
// SATU PINTU tulis/baca tabel `articles` (pola UpsertVolumeStats).
// Whitelist ketat + JSON guard — baris parsial tulis dgn is_complete=0
// (resume retry, pola stage).

// License status 4 kelas (doc 43 §5.5 — approve 14 Okt):
// open = CC license (baca+pakai bebas, wajib sitasi) · free_not_open =
// gratis tanpa open license (kasus user) · paid · unknown (antrean Fase 3.5).
const (
	LicenseOpen      = "open"
	LicenseFreeNotOA = "free_not_open"
	LicensePaid      = "paid"
	LicenseUnknown   = "unknown"
	LanguageID       = "id"
	LanguageEN       = "en"
	LanguageMixed    = "mixed"
	LanguageUnknown  = "unknown"
	ArticleSourceOAI = "oai"
	// Sumber API (C3b opsi A — approve user 27 Okt 2026): OAI gagal →
	// artikel primer datang dari API publik resmi. Kolom DB tanpa CHECK
	// (whitelist murni Go) → penambahan ini tanpa migrasi skema.
	ArticleSourceCrossref = "crossref"
	ArticleSourceDOAJ     = "doaj"
	ArticleSourceLand     = "landing"
	// Sumber TOC (Tahap D / S2b — approve user 11 Des 2026): baris
	// hasil issue-TOC harvest (baca issue_url → daftar artikel →
	// ingest). Terpisah dari `landing` agar provenance jujur & audit
	// "berapa dari TOC" bisa dihitung. Tanpa CHECK → tanpa migrasi.
	ArticleSourceToc = "toc"
)

// ==== C7 B-additive (doc 43 §6.x.7-8 — approve user 27 Okt 2026) ====
// 2 atribut TERPISAH (skala #1: 2 dimensi beda = beda kolom):
//   - oa_status = AKSES pembaca: free (baca gratis) · paid (ada tarif) ·
//     restricted (ditutup TANPA tarif: login/embargo) · unknown (probe gagal
//     — JANGAN ditebak; 403-WAF = unknown, bukan restricted).
//   - license_type = LISENSI yang benar2 TERTULIS: tipe CC kanonik
//     ("CC BY-SA 4.0" / "CC0") · all_rights_reserved (HANYA bila eksplisit) ·
//     unknown (Not Stated — absennya bukti ≠ bukti ARR; §6.x.7 putaran 3).
const (
	OAFree       = "free"
	OAPaid       = "paid"
	OARestricted = "restricted"
	OAUnknown    = "unknown"
	// LicenseTypeARR all_rights_reserved — teks eksplisit ("Copyright © … All
	// Rights Reserved"), bukan asumsi hukum. LicenseTypeUnknown = Not Stated.
	LicenseTypeARR     = "all_rights_reserved"
	LicenseTypeUnknown = "unknown"
)

// reCCTypeLabel = whitelist tipe CC kanonik (murni Go, pola whitelist
// license_status). Urutan alternatif terpanjang-dulu (RE2 leftmost-first):
// "CC BY-NC-SA 4.0" jangan terpotong jadi "CC BY-NC". Versi = token angka
// ("4.0", "3.0", "1.0") — cc0/CC0 punya versi sendiri ("CC0 1.0").
var reCCTypeLabel = regexp.MustCompile(
	`^(?:CC BY(?:-(?:NC-ND|NC-SA|NC|ND|SA))?(?: \d+(?:\.\d+)*)?|CC0(?: \d+(?:\.\d+)*)?)$`)

// ValidLicenseType = whitelist license_type (doc 43 §6.x.8 D1): tipe CC
// kanonik · all_rights_reserved · unknown. Nilai liar DITOLAK sebelum masuk DB.
func ValidLicenseType(t string) bool {
	return t == LicenseTypeUnknown || t == LicenseTypeARR || reCCTypeLabel.MatchString(t)
}

// ValidOAStatus = whitelist oa_status: free|paid|restricted|unknown.
func ValidOAStatus(s string) bool {
	return s == OAFree || s == OAPaid || s == OARestricted || s == OAUnknown
}

// AuthorRow = 1 penulis artikel (P1-1 — review data C3 G1: "artikel tanpa
// penulis"): urutan = index dlm slice per source (writer hitung pos 1-based);
// source = jejak capture (oai dc:creator | crossref author[] | doaj bibjson).
// SEMUA sumber tersimpan (tak ada pemenang — pembaca pilih; jujur).
type AuthorRow struct {
	Name   string
	Source string // whitelist: oai|crossref|doaj|landing
}

// SubjectRow = 1 subject bibliografis per artikel (P1-3 — review data C3
// G2/G4): TERPISAH dari keywords_json (indeks) — provenance per baris;
// source = oai (dc:subject) | crossref (subject[]).
type SubjectRow struct {
	Subject string
	Source  string // whitelist: oai|crossref|doaj|landing
}

// ValidMetaSource = whitelist source children meta P1 (pola whitelist
// ArticleRow.Source — nilai liar DITOLAK sebelum menyentuh DB).
func ValidMetaSource(s string) bool {
	return s == ArticleSourceOAI || s == ArticleSourceCrossref ||
		s == ArticleSourceDOAJ || s == ArticleSourceLand ||
		s == ArticleSourceToc
}

// nilInt64 = pointer → argumen SQL: nil → NULL (jujur "tak tersedia"),
// berisi → nilai (termasuk 0 nyata). Pola nilIfEmpty utk int64.
func nilInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// ArticleRow = input tulis 1 baris korpus artikel.
type ArticleRow struct {
	JournalID     int64
	RecordID      string // OAI identifier / URL landing
	VolumeNo      int64  // 0 = null (citation gagal parse — jujur)
	IssueNo       int64
	Year          int64
	Title         string
	DOI           string // "" = null
	ArticleURL    string
	AbstractID    string // "" = null
	AbstractEN    string // "" = null
	Language      string // id|en|mixed|unknown
	KeywordsJSON  string // `[{"kw","src","lang"}]` — "[]" bila kosong
	LicenseStatus string // open|free_not_open|paid|unknown (LEGACY arsip)
	LicenseURL    string // "" = null
	OAStatus      string // C7: free|paid|restricted|unknown ("" → "unknown")
	LicenseType   string // C7: "CC BY-SA 4.0"|CC0|all_rights_reserved|unknown ("" → "unknown")
	Source        string // oai|crossref|doaj|landing
	IsComplete    bool
	Provenance    string // JSON object — "{}" bila kosong
	// ==== P1-1/2/3 (review data C3 — approve user 10 Des 2026) ====
	// children REPLACE penuh per (journal,record) saat upsert — rerun tak
	// menumpuk; counts = NULL bila nil (sumber tak menyediakan — jujur).
	Authors        []AuthorRow
	Subjects       []SubjectRow
	CitationCount  *int64 // is-referenced-by-count (Crossref) — NULL = tak tersedia
	ReferenceCount *int64 // reference-count (Crossref) — NULL = tak tersedia
	// ==== S1 (spesifikasi v2.1 — kontrak 14 Des 2026) ====
	// Halaman dari Crossref (parseCrossrefPage): "" = NULL (jujur — sumber
	// tak mengirim). Hukum tulis di UpsertArticle = pola year 6C: nilai
	// non-NULL menang (koreksi sah), NULL tak pernah menghapus isi lama.
	PageFirst string
	PageLast  string
}

// UpsertArticle tulis 1 baris artikel (idempotent: rerun timpa penuh dgn
// retrieved_at segar — pola UpsertVolumeStats).
func (s *Store) UpsertArticle(a ArticleRow) error {
	if a.LicenseStatus != LicenseOpen && a.LicenseStatus != LicenseFreeNotOA &&
		a.LicenseStatus != LicensePaid && a.LicenseStatus != LicenseUnknown {
		return fmt.Errorf("articles: license_status %q di luar whitelist 4 kelas (journal %d rec %q)",
			a.LicenseStatus, a.JournalID, a.RecordID)
	}
	if a.Language != LanguageID && a.Language != LanguageEN &&
		a.Language != LanguageMixed && a.Language != LanguageUnknown {
		return fmt.Errorf("articles: language %q di luar whitelist id|en|mixed|unknown (journal %d rec %q)",
			a.Language, a.JournalID, a.RecordID)
	}
	if a.Source != ArticleSourceOAI && a.Source != ArticleSourceCrossref &&
		a.Source != ArticleSourceDOAJ && a.Source != ArticleSourceLand &&
		a.Source != ArticleSourceToc {
		return fmt.Errorf("articles: source %q di luar whitelist oai|crossref|doaj|landing|toc (journal %d rec %q)",
			a.Source, a.JournalID, a.RecordID)
	}
	// C7: default jujur "" → unknown (db lama / pemanggil lama tanpa atribut),
	// lalu whitelist ketat — nilai liar ditolak sebelum menyentuh DB.
	if a.OAStatus == "" {
		a.OAStatus = OAUnknown
	}
	if !ValidOAStatus(a.OAStatus) {
		return fmt.Errorf("articles: oa_status %q di luar whitelist free|paid|restricted|unknown (journal %d rec %q)",
			a.OAStatus, a.JournalID, a.RecordID)
	}
	if a.LicenseType == "" {
		a.LicenseType = LicenseTypeUnknown
	}
	if !ValidLicenseType(a.LicenseType) {
		return fmt.Errorf("articles: license_type %q di luar whitelist CC-kanonik|all_rights_reserved|unknown (journal %d rec %q)",
			a.LicenseType, a.JournalID, a.RecordID)
	}
	if a.KeywordsJSON == "" {
		a.KeywordsJSON = "[]" // G4-style default valid
	}
	if !json.Valid([]byte(a.KeywordsJSON)) {
		return fmt.Errorf("articles: keywords bukan JSON valid (journal %d rec %q)", a.JournalID, a.RecordID)
	}
	if a.Provenance == "" {
		a.Provenance = "{}"
	}
	if !json.Valid([]byte(a.Provenance)) {
		return fmt.Errorf("articles: provenance bukan JSON valid (journal %d rec %q)", a.JournalID, a.RecordID)
	}
	// P1: guard children & counts SEBELUM tx (pola whitelist di atas —
	// nilai liar tak pernah menyentuh DB).
	for _, au := range a.Authors {
		if !ValidMetaSource(au.Source) {
			return fmt.Errorf("articles: author source %q di luar whitelist oai|crossref|doaj|landing|toc (journal %d rec %q)",
				au.Source, a.JournalID, a.RecordID)
		}
	}
	for _, su := range a.Subjects {
		if !ValidMetaSource(su.Source) {
			return fmt.Errorf("articles: subject source %q di luar whitelist oai|crossref|doaj|landing|toc (journal %d rec %q)",
				su.Source, a.JournalID, a.RecordID)
		}
	}
	if a.CitationCount != nil && *a.CitationCount < 0 {
		return fmt.Errorf("articles: citation_count %d negatif (journal %d rec %q)",
			*a.CitationCount, a.JournalID, a.RecordID)
	}
	if a.ReferenceCount != nil && *a.ReferenceCount < 0 {
		return fmt.Errorf("articles: reference_count %d negatif (journal %d rec %q)",
			*a.ReferenceCount, a.JournalID, a.RecordID)
	}
	complete := 0
	if a.IsComplete {
		complete = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("articles: begin journal %d rec %q: %w", a.JournalID, a.RecordID, err)
	}
	defer tx.Rollback() // no-op bila sudah commit — pola tx idempoten
	// 6C: year COALESCE nol-timpa (pola 1A) — rerun tanpa tahun (excluded
	// NULL) TIDAK menghapus year terisi; koreksi non-NULL tetap menang.
	_, err = tx.Exec(`
		INSERT INTO articles
			(journal_id, record_id, volume_no, issue_no, year, title, doi,
			 article_url, abstract_id, abstract_en, language, keywords_json,
			 license_status, license_url, oa_status, license_type, source,
			 is_complete, provenance, retrieved_at, citation_count, reference_count,
			 page_first, page_last)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(journal_id, record_id) DO UPDATE SET
			volume_no = excluded.volume_no,
			issue_no = excluded.issue_no,
			year = COALESCE(excluded.year, articles.year),
			title = excluded.title,
			doi = excluded.doi,
			article_url = excluded.article_url,
			-- guard nol-timpa abstrak (fakta run v2.1 15 Des: 294 abstrak
			-- frozen HILANG saat refresh — fetch tanpa abstract menulis "").
			-- "" = excluded kosong → pertahankan lama; non-kosong = koreksi
			-- sah menang (fill-only, pola oa_status 2A / year 6C / S1).
			abstract_id = CASE WHEN COALESCE(excluded.abstract_id, '') = ''
				THEN articles.abstract_id ELSE excluded.abstract_id END,
			abstract_en = CASE WHEN COALESCE(excluded.abstract_en, '') = ''
				THEN articles.abstract_en ELSE excluded.abstract_en END,
			language = excluded.language,
			keywords_json = excluded.keywords_json,
			license_status = excluded.license_status,
			license_url = excluded.license_url,
			-- 2A (approve user 13 Des 2026): guard nol-timpa oa_status +
			-- provenance (pola COALESCE year 6C / guard C2 / oaprobe apply
			-- WHERE unknown) — rerun TAK BOLEH menurunkan bukti akses
			-- (probe %PDF / embargo) balik ke unknown; jejak bukti ikut
			-- bertahan. Baris unknown tetap bisa diisi (fill-only).
			oa_status = CASE WHEN articles.oa_status = 'unknown'
				THEN excluded.oa_status ELSE articles.oa_status END,
			provenance = CASE WHEN articles.oa_status = 'unknown'
				THEN excluded.provenance ELSE articles.provenance END,
			license_type = excluded.license_type,
			source = excluded.source,
			is_complete = excluded.is_complete,
			retrieved_at = excluded.retrieved_at,
			citation_count = excluded.citation_count,
			reference_count = excluded.reference_count,
			-- S1 (spec v2.1 — kontrak 14 Des 2026): halaman — pola year 6C
			-- (nilai non-NULL menang = koreksi Crossref sah; NULL tak
			-- pernah menghapus halaman lama dari run sebelumnya).
			page_first = COALESCE(excluded.page_first, articles.page_first),
			page_last = COALESCE(excluded.page_last, articles.page_last),
			-- S3 (spec v2.1 — keputusan user 15 Des: ATURAN ASIMETRIS):
			-- abstrak BARU terisi >50 → CLEAR 'no_abstract' (IFF sisi
			-- terisi→NULL; baris bertanda 8A yg kini ber-abstrak tak lagi
			-- boleh tertanda); abstrak kosong → status LAMA dipertahankan
			-- ('no_abstract' verifikasi 8A bertahan; NULL = belum dinilai
			-- → target A5 tetap hidup). INSERT baru = default NULL (belum
			-- dinilai). length() = karakter (rune) — identik dgn
			-- abstractKosong di Go.
			abstract_status = CASE WHEN COALESCE(length(excluded.abstract_id),0) > 50
				OR COALESCE(length(excluded.abstract_en),0) > 50
				THEN NULL ELSE abstract_status END`,
		a.JournalID, a.RecordID, intOrZero(a.VolumeNo), intOrZero(a.IssueNo),
		intOrZero(a.Year), a.Title, nilIfEmpty(a.DOI), a.ArticleURL,
		nilIfEmpty(a.AbstractID), nilIfEmpty(a.AbstractEN), a.Language,
		a.KeywordsJSON, a.LicenseStatus, nilIfEmpty(a.LicenseURL),
		a.OAStatus, a.LicenseType,
		a.Source, complete, a.Provenance, nowUTC(),
		nilInt64(a.CitationCount), nilInt64(a.ReferenceCount),
		nilIfEmpty(a.PageFirst), nilIfEmpty(a.PageLast),
	)
	if err != nil {
		return fmt.Errorf("articles: tulis journal %d rec %q: %w", a.JournalID, a.RecordID, err)
	}
	// P1 children: REPLACE penuh per record (DELETE lalu INSERT — rerun tak
	// menumpuk; pos authors = urutan per source 1-based; subject dedup per
	// (source, kata) — PK mencegah dobel).
	if _, err := tx.Exec(
		`DELETE FROM article_authors WHERE journal_id = ? AND record_id = ?`,
		a.JournalID, a.RecordID); err != nil {
		return fmt.Errorf("articles: hapus authors lama journal %d rec %q: %w", a.JournalID, a.RecordID, err)
	}
	if _, err := tx.Exec(
		`DELETE FROM article_subjects WHERE journal_id = ? AND record_id = ?`,
		a.JournalID, a.RecordID); err != nil {
		return fmt.Errorf("articles: hapus subjects lama journal %d rec %q: %w", a.JournalID, a.RecordID, err)
	}
	posPerSource := map[string]int{}
	for _, au := range a.Authors {
		name := strings.TrimSpace(au.Name)
		if name == "" {
			continue // penulis kosong = tak layak baris (jujur)
		}
		posPerSource[au.Source]++
		if _, err := tx.Exec(
			`INSERT INTO article_authors (journal_id, record_id, source, pos, name)
			 VALUES (?, ?, ?, ?, ?)`,
			a.JournalID, a.RecordID, au.Source, posPerSource[au.Source], name); err != nil {
			return fmt.Errorf("articles: tulis author journal %d rec %q: %w", a.JournalID, a.RecordID, err)
		}
	}
	seenSubj := map[string]bool{}
	for _, su := range a.Subjects {
		term := strings.TrimSpace(su.Subject)
		if term == "" {
			continue
		}
		key := su.Source + "\x00" + strings.ToLower(term)
		if seenSubj[key] {
			continue // dup persis dalam 1 source = baris sama (PK) — skip
		}
		seenSubj[key] = true
		if _, err := tx.Exec(
			`INSERT INTO article_subjects (journal_id, record_id, source, subject)
			 VALUES (?, ?, ?, ?)`,
			a.JournalID, a.RecordID, su.Source, term); err != nil {
			return fmt.Errorf("articles: tulis subject journal %d rec %q: %w", a.JournalID, a.RecordID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("articles: commit journal %d rec %q: %w", a.JournalID, a.RecordID, err)
	}
	return nil
}

// CountArticles = total + complete utk 1 jurnal (audit resume pass-1).
func (s *Store) CountArticles(journalID int64) (total, complete int, err error) {
	err = s.db.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(is_complete), 0)
		FROM articles WHERE journal_id = ?`, journalID,
	).Scan(&total, &complete)
	return
}

// ArticleID = id baris per (journal, record) — kunci utk merge S2 pasca-
// upsert (UpdateAuthorAffiliations butuh id; caller baru saja menulis
// barisnya). Baris tak ada → error (jujur — bukan 0 sunyi).
func (s *Store) ArticleID(journalID int64, recordID string) (int64, error) {
	var id int64
	if err := s.db.QueryRow(
		`SELECT id FROM articles WHERE journal_id = ? AND record_id = ?`,
		journalID, recordID).Scan(&id); err != nil {
		return 0, fmt.Errorf("articles: cari id j%d %s: %w", journalID, recordID, err)
	}
	return id, nil
}

// Articles = baca baris 1 jurnal (gold-test & audit); urut record_id.
// keywords_json COALESCE '[]': baris frozen turunan bisa NULL (fakta 15 Des
// — 88 baris source=toc ditulis proses freeze dgn NULL; raw=0) → representasi
// jujur NULL = "[]" (tak ada keyword) — tanpa ini pass2 TF-IDF gagal Scan.
func (s *Store) Articles(journalID int64) ([]ArticleRow, error) {
	rows, err := s.db.Query(`
		SELECT journal_id, record_id, volume_no, issue_no, year, title,
		       COALESCE(doi, ''), article_url, COALESCE(abstract_id, ''),
		       COALESCE(abstract_en, ''), language, COALESCE(keywords_json, '[]'),
		       license_status, COALESCE(license_url, ''),
		       oa_status, license_type, source,
		       is_complete, provenance
		FROM articles WHERE journal_id = ? ORDER BY record_id`, journalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArticleRow
	for rows.Next() {
		var a ArticleRow
		// volume_no/issue_no/year NULL = gagal parse citation (jujur G2) —
		// Scan via NullInt64 (artikel tanpa vol wajar utk korpus).
		var vol, iss, yr, comp sql.NullInt64
		if err := rows.Scan(&a.JournalID, &a.RecordID, &vol, &iss, &yr,
			&a.Title, &a.DOI, &a.ArticleURL, &a.AbstractID, &a.AbstractEN,
			&a.Language, &a.KeywordsJSON, &a.LicenseStatus, &a.LicenseURL,
			&a.OAStatus, &a.LicenseType, &a.Source, &comp, &a.Provenance); err != nil {
			return nil, err
		}
		a.VolumeNo, a.IssueNo, a.Year = vol.Int64, iss.Int64, yr.Int64
		a.IsComplete = comp.Valid && comp.Int64 == 1
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateArticleKeywords = tulis keywords_json utk pass 2 (TF-IDF) —
// hanya kolom keywords + provenance + retrieved_at (idempotent).
func (s *Store) UpdateArticleKeywords(journalID int64, recordID, keywordsJSON, provenance string) error {
	if !json.Valid([]byte(keywordsJSON)) {
		return fmt.Errorf("articles: keywords pass-2 bukan JSON valid (journal %d rec %q)", journalID, recordID)
	}
	if !json.Valid([]byte(provenance)) {
		return fmt.Errorf("articles: provenance pass-2 bukan JSON valid (journal %d rec %q)", journalID, recordID)
	}
	res, err := s.db.Exec(`
		UPDATE articles SET keywords_json = ?, provenance = ?, retrieved_at = ?
		WHERE journal_id = ? AND record_id = ?`,
		keywordsJSON, provenance, nowUTC(), journalID, recordID)
	if err != nil {
		return fmt.Errorf("articles: update keywords journal %d rec %q: %w", journalID, recordID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("articles: rec %q tidak ada di journal %d", recordID, journalID)
	}
	return nil
}

// ==== S3 (spesifikasi scraper v2.1 — kontrak 14 Des 2026; rekonsiliasi
// keputusan user 15 Des: ATURAN ASIMETRIS vs mekanisme A5/8A) ====
//
// Aturan tunggal "kosong": abstrak = NULL ("" di Go) ATAU ≤50 karakter
// (rune — identik dgn length() SQLite). Slogan pendek ("Cover and Table
// of Content" — 4 baris di raw) = kosong, bukan abstrak. Asimetris:
// sisi "terisi → NULL" dijaga PENUH (semua jalur tulis); sisi "kosong →
// 'no_abstract'" hanya oleh mekanisme verifikasi (MarkNoAbstract) —
// supaya INSERT tetap "belum dinilai" (target A5 hidup) & bukti 8A
// (yang sudah bertanda) tak hilang artinya.

// abstractKosong = apakah 1 kolom abstrak dianggap kosong (≤50 char).
func abstractKosong(s string) bool {
	return utf8.RuneCountInString(s) <= 50
}

// abstractStatusBaru = aturan IFF utk nilai DITULIS lewat jalur "isi
// abstrak" (UpdateArticleAbstract): kedua kolom kosong → 'no_abstract';
// selain itu → "" (= NULL di writer).
func abstractStatusBaru(absID, absEN string) string {
	if abstractKosong(absID) && abstractKosong(absEN) {
		return "no_abstract"
	}
	return ""
}

// UpdateArticleAbstract = A5 backfill (doc 47 §7 Tahap A5): isi abstract_id/
// abstract_en dari landing HANYA bila kedua kolom masih NULL — guard di
// WHERE tak pernah menimpa data sumber (rerun idempoten). Catatan urutan:
// upsert corpus menimpa abstract ke NULL saat re-scrape (UpsertArticle
// abstract_id = excluded.abstract_id) → A5 wajib dijalankan SETELAH pass
// corpus. Return baris kena: 1 = terisi · 0 = sudah terisi / id tak ada
// (jujur — caller menghitung, bukan error).
// S3 (spec v2.1): status ikut aturan atas nilai baru — teks ≤50 (masih
// "kosong") → 'no_abstract'; >50 (abstrak sah) → NULL (clear, pola 8A).
func (s *Store) UpdateArticleAbstract(id int64, absID, absEN string) (int64, error) {
	if (absID == "") == (absEN == "") {
		return 0, fmt.Errorf("articles: update abstrak id %d butuh tepat SATU kolom terisi (id=%q en=%q)", id, absID, absEN)
	}
	// abstract_status ikut diatur (8A + S3): abstrak sah (>50) → 'no_abstract'
	// batal otomatis; teks pendek ≤50 → tetap "kosong" (jujur — slogan bukan
	// abstrak). Tak pernah ada baris abstrak+bertanda.
	res, err := s.db.Exec(`
		UPDATE articles SET abstract_id = ?, abstract_en = ?, abstract_status = ?
		WHERE id = ? AND abstract_id IS NULL AND abstract_en IS NULL`,
		nilIfEmpty(absID), nilIfEmpty(absEN),
		nilIfEmpty(abstractStatusBaru(absID, absEN)), id)
	if err != nil {
		return 0, fmt.Errorf("articles: update abstrak id %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("articles: update abstrak id %d rows: %w", id, err)
	}
	return n, nil
}

// MarkNoAbstract = T8/8A (approve user 12 Des 2026): tandai artikel
// TERBUKTI tanpa abstrak — verifikasi sampel 8A (st=200, halaman utuh,
// extractor lolos aturan menolak) · TANPA penghapusan data (9A: tambah,
// jangan kurangi). Guard jujur per baris: abstrak harus NULL (baris
// ber-abstrak DITOLAK) + status harus NULL (idempoten — rerun = 0).
// Return baris tertanda (caller menghitung, bukan error).
func (s *Store) MarkNoAbstract(ids []int64) (int64, error) {
	return s.MarkNoAbstractValue(ids, "no_abstract")
}

// MarkNoAbstractValue = inti MarkNoAbstract dgn nilai eksplisit — guard
// whitelist nilai DITOLAK SEBELUM menyentuh DB (pola whitelist writer).
// S3 (spec v2.1): guard "kosong" diperluas — kedua kolom NULL ATAU ≤50
// karakter (aturan S3; baris slogan pendek ikut tertanda — 4 baris
// "Cover and Table of Content" di raw kini lolos guard). Guard tetap:
// abstrak >50 = ber-abstrak DITOLAK · status harus NULL (idempoten).
func (s *Store) MarkNoAbstractValue(ids []int64, nilai string) (int64, error) {
	if nilai != "no_abstract" {
		return 0, fmt.Errorf("articles: abstract_status %q di luar whitelist ('no_abstract')", nilai)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	var total int64
	// Batch kecil (SQLite limit variabel default 999) — deterministik urut id.
	for i := 0; i < len(ids); i += 500 {
		end := i + 500
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[i:end]
		ph := strings.Repeat("?,", len(chunk))
		ph = ph[:len(ph)-1]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, nilai)
		for _, id := range chunk {
			args = append(args, id)
		}
		res, err := s.db.Exec(`
			UPDATE articles SET abstract_status = ?
			WHERE id IN (`+ph+`)
			  AND (abstract_id IS NULL OR length(abstract_id) <= 50)
			  AND (abstract_en IS NULL OR length(abstract_en) <= 50)
			  AND abstract_status IS NULL`, args...)
		if err != nil {
			return total, fmt.Errorf("articles: tandai no_abstract: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("articles: tandai no_abstract rows: %w", err)
		}
		total += n
	}
	return total, nil
}

// AbstractTarget = 1 baris kandidat backfill abstrak A5 (doc 47 §7).
type AbstractTarget struct {
	ID         int64
	JournalID  int64  // konteks log
	ArticleURL string // selalu terisi (filter di bawah) — doi.org dst
	Title      string // utk gerbang identitas R3 (judul halaman ≡ judul artikel)
}

// AbstractBackfillTargets = kandidat A5: kedua abstract NULL + punya URL +
// BUKAN source=oai (A1 10 Des 2026: baris oai tanpa abstrak terbukti
// sumbernya kosong / non-artikel → urusan fase pembersihan §8) +
// BUKAN bertanda no_abstract (8A: baris terverifikasi kosong tak di-GET
// ulang sia-sia — eliminasi, bukan penghapusan data). Urut id
// (determinisme). Pemanggil stage A5 memanggil ULANG untuk verifikasi:
// sisa == target − filled (tulisan di luar run ini = ketidakcocokan → jujur).
func (s *Store) AbstractBackfillTargets() ([]AbstractTarget, error) {
	rows, err := s.db.Query(`
		SELECT id, journal_id, article_url, title FROM articles
		WHERE abstract_id IS NULL AND abstract_en IS NULL
		  AND article_url IS NOT NULL AND article_url != ''
		  AND source != 'oai'
		  AND (abstract_status IS NULL OR abstract_status != 'no_abstract')
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("articles: kandidat backfill abstrak: %w", err)
	}
	defer rows.Close()
	var out []AbstractTarget
	for rows.Next() {
		var t AbstractTarget
		if err := rows.Scan(&t.ID, &t.JournalID, &t.ArticleURL, &t.Title); err != nil {
			return nil, fmt.Errorf("articles: scan kandidat backfill: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// AllArticles = baca seluruh korpus (pass 2 TF-IDF & gold-test) — urut
// journal_id, record_id (determinisme).
func (s *Store) AllArticles() ([]ArticleRow, error) {
	jids, err := s.articleJournalIDs()
	if err != nil {
		return nil, err
	}
	var out []ArticleRow
	for _, id := range jids {
		as, err := s.Articles(id)
		if err != nil {
			return nil, err
		}
		out = append(out, as...)
	}
	return out, nil
}

// CorpusTarget = baris stage corpus pass 1 (pola VolumeTarget): scope -rank
// + kanonik (basis URL OAI) + ISSN utk Crossref + resume (EXISTS artikel
// complete — jurnal di-skip bila sudah terisi penuh).
type CorpusTarget struct {
	ID        int64
	Name      string
	ISSN      string // print_issn (utama Crossref)
	EISSN     string // fallback bila print kosong
	Canonical string // source_profile.canonical_url — fallback OAI (+"/oai"); G17b: kosong → COALESCE ke journals.ojs_url (URL resmi dari stage sinta)
	OAIResmi  string // journal_enrichment.garuda_oai_url — URL OAI RESMI Garuda (prioritas E5; 252 terisi; "" = fallback canonical)
	Complete  bool   // resume: ada baris articles is_complete=1
	// Kolom journals.oai_partial (doc 46): OAIMeasured = pernah diukur (bukan
	// NULL); OAIPartial = defisit server (1). Jalur API-merge/gagal/tanpa
	// sinyal total = NULL → Measured=false (jujur: tak ada bukti total).
	OAIMeasured bool
	OAIPartial  bool
}

// CorpusTargets = jurnal scope -rank utk driver corpus, urut id. Termasuk
// TANPA kanonik/resmi (driver kategori NoCanonical jujur — 0 GET).
func (s *Store) CorpusTargets(ranks []int) ([]CorpusTarget, error) {
	where, args := rankWhere(ranks)
	rows, err := s.db.Query(`
		SELECT j.id, j.name, COALESCE(j.print_issn, ''), COALESCE(j.electronic_issn, ''),
		       COALESCE(NULLIF(sp.canonical_url, ''), NULLIF(j.ojs_url, ''), ''),
		       COALESCE(e.garuda_oai_url, ''),
		       CASE WHEN EXISTS (SELECT 1 FROM articles a
		                         WHERE a.journal_id = j.id AND a.is_complete = 1)
		            THEN 1 ELSE 0 END,
		       j.oai_partial
		FROM journals j
		LEFT JOIN journal_source_profile sp ON sp.journal_id = j.id
		LEFT JOIN journal_enrichment e ON e.journal_id = j.id`+where+`
		ORDER BY j.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CorpusTarget
	for rows.Next() {
		var t CorpusTarget
		var comp int
		var op sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Name, &t.ISSN, &t.EISSN, &t.Canonical, &t.OAIResmi, &comp, &op); err != nil {
			return nil, err
		}
		t.Complete = comp == 1
		t.OAIMeasured = op.Valid
		t.OAIPartial = op.Valid && op.Int64 == 1
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetOAIPartial menulis sinyal kelengkapan OAI per jurnal (doc 46 §6):
// partial=true → 1 (defisit terbukti), false → 0 (terbukti tak ada defisit).
// Dipanggil HANYA saat OAI terjangkau: sukses ListRecords dgn completeListSize
// ATAU noRecordsMatch (server menjawab eksplisit). Jalur API-merge/gagal/
// tanpa sinyal total MEMBIARKAN NULL (tak terukur — jujur). Idempoten: run
// berikut menimpa nilai.
func (s *Store) SetOAIPartial(id int64, partial bool) error {
	v := 0
	if partial {
		v = 1
	}
	if _, err := s.db.Exec(`UPDATE journals SET oai_partial = ? WHERE id = ?`, v, id); err != nil {
		return fmt.Errorf("set oai_partial j%d: %w", id, err)
	}
	return nil
}

func (s *Store) articleJournalIDs() ([]int64, error) {
	rows, err := s.db.Query(`SELECT DISTINCT journal_id FROM articles ORDER BY journal_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
