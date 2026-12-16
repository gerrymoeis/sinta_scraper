package storage

// ==== hostmap.go — Tahap B1 (approve user 16 Des 2026): HOST MAP ========
//
// Masalah (review freeze-v2): 106 baris gagal abstract-3 semuanya
// ber-`article_url` di host MATI (dns/refused/timeout) atau doi.org yang
// di-redirect ke host mati — abstrak tak akan pernah terisi selama URL
// lama dipertahankan. Riset Tahap A (16 Des) memilih rantai perbaikan
// berjenjang (search engine DITOLAK — fakta CAPTCHA DDG); stage hostmap
// MENULIS ULANG `articles.article_url` ke padanan HIDUP + jejak provenance
// `$.hostfix[]` (riwayat penuh: from/to/method/at — 9A: tambah jangan
// kurangi; raw & frozen-v1 TAK disentuh).
//
// Filter kandidat = IDENTIK AbstractBackfillTargets (abstract NULL + punya
// URL + non-oai + bukan no_abstract) — stage ini memperbaiki URL agar
// stage abstract BELAKANGAN bisa mengisi. Urut id (determinisme).
//
// Writer tunggal + idempoten (pola UpdateArticleAbstract): rerun dengan
// URL sama → 0 baris, provenance tak bertambah.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// hostMapMethods = whitelist metode rewrite (pola whitelist writer —
// metode di luar daftar DITOLAK sebelum menyentuh DB, jujur).
var hostMapMethods = map[string]bool{
	"host-substitusi": true, // tier 1: ganti origin (manual + journal_urls 200)
	"openalex-doi":    true, // tier 2: OpenAlex by DOI (landing/mirror pdf)
	"browse-toc":      true, // tier 3: browse TOC bepress vol/iss/seq
	"oai-map":         true, // tier 4: peta DOI→landing dari OAI-PMH
	"site-search":     true, // tier 5: site-search OJS (query=doi)
	"wayback":         true, // tier 6: snapshot Wayback (https)
}

// HostMapTarget = 1 baris kandidat stage hostmap — field pemetaan utk
// tier OAI/browse (doi + vol/iss ada di DB, fakta 16 Des).
type HostMapTarget struct {
	ID         int64
	JournalID  int64  // konteks log + kunci kandidat per-jurnal
	RecordID   string // konteks log
	ArticleURL string // selalu terisi (filter di bawah) — lama/mati
	Title      string // gerbang identitas judulCocok
	DOI        string // tier openalex/oai/site-search (COALESCE '')
	VolumeNo   int64  // tier browse-TOC (COALESCE 0 = tanpa vol → skip)
	IssueNo    int64
	Year       int64
}

// HostMapTargets = kandidat stage hostmap — filter IDENTIK
// AbstractBackfillTargets (lihat komentar di atas). Pemanggil boleh
// memanggil ULANG utk verifikasi (idempoten — baris ter-rewrite tetap
// kandidat abstraknya belum terisi; urutan stage: hostmap → abstract).
func (s *Store) HostMapTargets() ([]HostMapTarget, error) {
	rows, err := s.db.Query(`
		SELECT id, journal_id, record_id, article_url, COALESCE(title, ''),
		       COALESCE(doi, ''), COALESCE(volume_no, 0), COALESCE(issue_no, 0),
		       COALESCE(year, 0)
		FROM articles
		WHERE abstract_id IS NULL AND abstract_en IS NULL
		  AND article_url IS NOT NULL AND article_url != ''
		  AND source != 'oai'
		  AND (abstract_status IS NULL OR abstract_status != 'no_abstract')
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("articles: kandidat hostmap: %w", err)
	}
	defer rows.Close()
	var out []HostMapTarget
	for rows.Next() {
		var t HostMapTarget
		if err := rows.Scan(&t.ID, &t.JournalID, &t.RecordID, &t.ArticleURL,
			&t.Title, &t.DOI, &t.VolumeNo, &t.IssueNo, &t.Year); err != nil {
			return nil, fmt.Errorf("articles: scan kandidat hostmap: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateArticleURL = tulis ulang `articles.article_url` + jejak provenance
// `$.hostfix[]` (array riwayat — entri lama TAK pernah ditimpa). Guard
// DITOLAK SEBELUM menyentuh DB: method di luar whitelist · URL bukan
// http(s) dgn host kosong. Idempoten: URL sama → 0 baris (provenance pun
// tak disentuh). Return baris kena (caller menghitung, bukan error).
func (s *Store) UpdateArticleURL(id int64, newURL, method string) (int64, error) {
	if !hostMapMethods[method] {
		return 0, fmt.Errorf("articles: method hostmap %q di luar whitelist", method)
	}
	u, err := url.Parse(strings.TrimSpace(newURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return 0, fmt.Errorf("articles: URL hostmap %q bukan http(s) valid", newURL)
	}
	newURL = strings.TrimSpace(newURL)

	// URL lama = `from` jejak provenance (baca SEBELUM update — id tak ada
	// → ErrNoRows → lewati jejak; caller tetap dapat 0 baris, jujur).
	var lama string
	if err := s.db.QueryRow(`SELECT COALESCE(article_url, '') FROM articles WHERE id = ?`, id).
		Scan(&lama); err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, fmt.Errorf("articles: hostmap baca URL lama id %d: %w", id, err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("articles: hostmap tx: %w", err)
	}
	defer tx.Rollback() // no-op bila sudah Commit

	// Idempoten: ubah HANYA bila berbeda (pola guard WHERE UpdateArticleAbstract).
	res, err := tx.Exec(`
		UPDATE articles SET article_url = ?
		WHERE id = ? AND (article_url IS NULL OR article_url != ?)`,
		newURL, id, newURL)
	if err != nil {
		return 0, fmt.Errorf("articles: hostmap update id %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("articles: hostmap update id %d rows: %w", id, err)
	}
	if n == 0 {
		return 0, nil // id tak ada / sudah sama — idempoten, jujur
	}

	// Jejak provenance: baca → append hostfix → tulis (dalam tx yang sama).
	var prov string
	if err := tx.QueryRow(`SELECT provenance FROM articles WHERE id = ?`, id).
		Scan(&prov); err != nil {
		return 0, fmt.Errorf("articles: hostmap baca provenance id %d: %w", id, err)
	}
	provBaru, err := tambahHostfix(prov, hostfixEntry{
		From: lama, To: newURL, Method: method, At: nowUTC(),
	})
	if err != nil {
		return 0, fmt.Errorf("articles: hostmap provenance id %d: %w", id, err)
	}
	if _, err := tx.Exec(`UPDATE articles SET provenance = ? WHERE id = ?`,
		provBaru, id); err != nil {
		return 0, fmt.Errorf("articles: hostmap tulis provenance id %d: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("articles: hostmap commit id %d: %w", id, err)
	}
	return n, nil
}

// hostfixEntry = 1 jejak perbaikan URL (riwayat di $.hostfix[]).
type hostfixEntry struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Method string `json:"method"`
	At     string `json:"at"`
}

// tambahHostfix = append entri ke array `hostfix` dalam JSON provenance
// TANPA menyentuh kunci lain (toc/dll utuh — 9A). JSON rusak/kosong →
// mulai objek baru (jujur: jejak lama yang rusak tak bisa dipertahankan,
// tapi TAK dihapus paksa — hanya di-start ulang bila bukan JSON objek).
func tambahHostfix(prov string, e hostfixEntry) (string, error) {
	obj := map[string]json.RawMessage{}
	prov = strings.TrimSpace(prov)
	if prov != "" && json.Valid([]byte(prov)) {
		if err := json.Unmarshal([]byte(prov), &obj); err != nil {
			return "", fmt.Errorf("provenance bukan objek JSON: %w", err)
		}
	}
	var lama []hostfixEntry
	if raw, ok := obj["hostfix"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &lama); err != nil {
			return "", fmt.Errorf("hostfix lama bukan array: %w", err)
		}
	}
	lama = append(lama, e)
	raw, err := json.Marshal(lama)
	if err != nil {
		return "", err
	}
	obj["hostfix"] = raw
	out, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// LiveJournalURLs = kandidat tier substitusi dari journal_urls — HANYA
// http_status=200 (sudah terverifikasi hidup oleh probe stage lain); NULL
// (belum dicek) dan non-200 DITOLAK (jujur — jangan pakai kandidat yang
// belum/bukan hidup). Urut url (determinisme).
func (s *Store) LiveJournalURLs(journalID int64) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT DISTINCT url FROM journal_urls
		WHERE journal_id = ? AND http_status = 200
		ORDER BY url`, journalID)
	if err != nil {
		return nil, fmt.Errorf("journal_urls: kandidat hidup j%d: %w", journalID, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, fmt.Errorf("journal_urls: scan kandidat j%d: %w", journalID, err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// JournalISSN = ISSN (print, elec) 1 jurnal utk verifikasi otomatis
// kandidat MANUAL (approve user 16 Des: "diverifikasi ISSN otomatis").
// Jurnal tak ada → error (jujur — bukan kosong sunyi).
func (s *Store) JournalISSN(journalID int64) (print, elec string, err error) {
	var p, e sql.NullString
	if err := s.db.QueryRow(`
		SELECT print_issn, electronic_issn
		FROM journals WHERE id = ?`, journalID).Scan(&p, &e); err != nil {
		return "", "", fmt.Errorf("journals: ISSN j%d: %w", journalID, err)
	}
	return p.String, e.String, nil
}
