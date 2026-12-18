package storage

// ==== S6b (approve user 18 Des 2026 — opsi B): target probe-OAI-only ====
//
// Riset fakta 18 Des: 47 jurnal done + canonical-ada tapi journal_source_profile
// .oai_url kosong — S6 asli (stage.go:480) hanya probe saat jurnal DIPROSES,
// dan done = resume skip → probe tak pernah jalan. Mekanisme baru ini HANYA
// mengisi oai_url (fill-if-empty), tanpa menyentuh status/canonical/fees.

// OAITarget = baris layak probe-OAI-only: canonical ADA + oai_url KOSONG.
type OAITarget struct {
	ID        int64
	Name      string
	Canonical string
	OAIURL    string // selalu "" (filter query — jujur utk log)
	GarudaOAI string // terisi → salinan tanpa GET (pola S6)
}

// OAITargets = semua jurnal dgn canonical terisi & oai_url kosong (urut id).
// Baris lengkap (oai_url terisi) TAK PERNAH masuk target → fill-if-empty
// ganda: di query maupun di SetSourceOAI.
func (s *Store) OAITargets() ([]OAITarget, error) {
	rows, err := s.db.Query(`
		SELECT sp.journal_id, j.name, sp.canonical_url,
		       COALESCE(sp.oai_url, ''), COALESCE(e.garuda_oai_url, '')
		FROM journal_source_profile sp
		JOIN journals j ON j.id = sp.journal_id
		LEFT JOIN journal_enrichment e ON e.journal_id = sp.journal_id
		WHERE COALESCE(sp.canonical_url, '') <> ''
		  AND COALESCE(sp.oai_url, '') = ''
		ORDER BY sp.journal_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OAITarget
	for rows.Next() {
		var t OAITarget
		if err := rows.Scan(&t.ID, &t.Name, &t.Canonical, &t.OAIURL, &t.GarudaOAI); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
