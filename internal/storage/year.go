package storage

import "fmt"

// ── Tahap 6C (approve user 12 Des 2026): isi articles.year yang NULL
// (946 baris · 7 jurnal · 88 halaman issue unik) — TANPA penghapusan/
// filter (9A: tambah, jangan kurangi). Guard "lengkapi hanya yang NULL"
// (keputusan user): year terisi TIDAK PERNAH ditimpa. ──

// batas tahun wajar (padanan volume.tahunMin/Max — lapis storage menolak
// nilai liar SEBELUM menyentuh DB, pola whitelist writer).
const (
	yearMinStore = 1900
	yearMaxStore = 2030
)

// YearTarget = SATU baris artikel year-NULL utk pengisian tahun.
//   - Toc = provenance.toc (URL halaman issue — sumber lapis-1);
//   - ArticleURL = landing artikel (sumber lapis-2 citation_* date);
//   - TwinYear = tahun artikel judul-sama pada jurnal sama (sumber lapis-3,
//     0-GET bila jaringan mati; 0 = tak ada twin).
type YearTarget struct {
	ID         int64
	JournalID  int64
	RecordID   string
	Toc        string
	ArticleURL string
	TwinYear   int
}

// YearNullTargets = SEMUA artikel year-NULL (urut deterministik journal,id)
// + twin-year via judul-sama (subquery twin id terkecil — data 12 Des:
// 43 dari 946 punya twin, nol konflik judul). provenance.toc / article_url
// absen → "" (jujur — caller tangani gagal GET).
func (s *Store) YearNullTargets() ([]YearTarget, error) {
	rows, err := s.db.Query(`
		SELECT a.id, a.journal_id, a.record_id,
		       COALESCE(json_extract(a.provenance, '$.toc'), ''),
		       COALESCE(a.article_url, ''),
		       COALESCE((SELECT b.year FROM articles b
		                  WHERE b.journal_id = a.journal_id
		                    AND b.title = a.title
		                    AND b.year IS NOT NULL
		                  ORDER BY b.id LIMIT 1), 0)
		FROM articles a
		WHERE a.year IS NULL
		ORDER BY a.journal_id, a.id`)
	if err != nil {
		return nil, fmt.Errorf("articles: target year-NULL: %w", err)
	}
	defer rows.Close()
	var out []YearTarget
	for rows.Next() {
		var t YearTarget
		var twin int64
		if err := rows.Scan(&t.ID, &t.JournalID, &t.RecordID, &t.Toc,
			&t.ArticleURL, &twin); err != nil {
			return nil, fmt.Errorf("articles: scan target year-NULL: %w", err)
		}
		t.TwinYear = int(twin)
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateArticleYear = isi year SATU artikel HANYA bila masih NULL (6C —
// keputusan user 12 Des: "lengkapi hanya yang NULL"). Guard per baris
// (WHERE year IS NULL): rerun idempoten (0 baris) + year terisi tak pernah
// ditimpa (9A: tambah jangan kurangi). Guard rentang [1900..2030] ditolak
// sebelum DB (pola whitelist writer). Return baris berubah — caller
// menghitung (pola UpdateArticleAbstract).
func (s *Store) UpdateArticleYear(id int64, year int) (int64, error) {
	if year < yearMinStore || year > yearMaxStore {
		return 0, fmt.Errorf("articles: update year id %d ditolak — %d di luar [1900..2030]",
			id, year)
	}
	res, err := s.db.Exec(
		`UPDATE articles SET year = ? WHERE id = ? AND year IS NULL`,
		year, id)
	if err != nil {
		return 0, fmt.Errorf("articles: update year id %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("articles: update year id %d rows: %w", id, err)
	}
	return n, nil
}

// ── Opsi B (approve user 12 Des 2026): DIAGNOSIS read-only issue year=0 ──

// Year0Issue = SATU entri issues[] dgn year=0 (placeholder) dari
// journal_volume_stats — target diagnosis (GET halaman issue → tahun riil,
// TANPA tulis DB). Window ikut di-scan: year-riil DALAM window = ancaman
// is_complete (klaim komplit padahal issue belum terhitung).
type Year0Issue struct {
	JournalID   int64
	Vol         int64 // 0 = gagal-parse volno (G2) — tetap target diagnosis
	No          int64
	IssueURL    string // "" = key absen (jujur — caller lewati)
	AnchorYear  int64
	WindowStart int64
	WindowEnd   int64
}

// Year0IssueTargets = SEMUA issue year=0 (json_each; urut deterministik
// journal,vol,no — pola YearNullTargets). year>0 TIDAK ikut. Field vol/no/
// issue_url absen → 0/"" (jujur, tanpa asumsi).
func (s *Store) Year0IssueTargets() ([]Year0Issue, error) {
	rows, err := s.db.Query(`
		SELECT s.journal_id, s.anchor_year, s.window_start, s.window_end,
		       COALESCE(json_extract(j.value, '$.vol'), 0),
		       COALESCE(json_extract(j.value, '$.no'), 0),
		       COALESCE(json_extract(j.value, '$.issue_url'), '')
		FROM journal_volume_stats s, json_each(s.issues) j
		WHERE json_extract(j.value, '$.year') = 0
		ORDER BY s.journal_id,
		       COALESCE(json_extract(j.value, '$.vol'), 0),
		       COALESCE(json_extract(j.value, '$.no'), 0)`)
	if err != nil {
		return nil, fmt.Errorf("volume_stats: target issue year=0: %w", err)
	}
	defer rows.Close()
	var out []Year0Issue
	for rows.Next() {
		var t Year0Issue
		if err := rows.Scan(&t.JournalID, &t.AnchorYear, &t.WindowStart,
			&t.WindowEnd, &t.Vol, &t.No, &t.IssueURL); err != nil {
			return nil, fmt.Errorf("volume_stats: scan issue year=0: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
