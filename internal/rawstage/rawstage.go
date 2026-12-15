package rawstage

// ==== rawstage.go — simpan body mentah Crossref per item (S5 §S5) ====
//
// SATU implementasi dipakai dua panggilan: corpus (route works + Crossref-
// primera) dan volume (route select) — nol duplikasi logika pecah-envelop.
// Dipanggil SEBELUM ParseCrossref* → parse gagal / ada bug parser → re-parse
// dari raw TANPA re-scrape (D97; keputusan user A 15 Des 2026: append-only,
// hanya 3 tabel spek — route DOAJ sengaja TANPA staging).

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"sinta-scraper/internal/storage"
)

// CrossrefItems = body route Crossref → entri raw per item. Body per item =
// json.RawMessage = byte PERSIS dari respons (bukan re-marshal) → re-parse
// nanti identik. Kunci urut: doi (lower-case pola derive) → url → reqURL#idx
// (route select=volume,issue,published kirim 3 field saja TANPA DOI/URL —
// fakta probe 15 Des 2026). reqURL kosong + item tanpa identitas = skip
// (record_id wajib — jujur). DOI kembar dalam SATU respons = keep pertama
// (fetched_at sama per batch → PK komposit tetap unik).
func CrossrefItems(body []byte, reqURL string) (ents []storage.RawEntry, skipped int, err error) {
	var env struct {
		Message struct {
			Items []json.RawMessage `json:"items"`
		} `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, 0, fmt.Errorf("bukan envelope works Crossref: %w", err)
	}
	seen := make(map[string]bool, len(env.Message.Items))
	for i, it := range env.Message.Items {
		var id struct {
			DOI string `json:"DOI"`
			URL string `json:"URL"`
		}
		_ = json.Unmarshal(it, &id) // gagal = identitas kosong → fallback (bukan fatal)
		key := strings.ToLower(strings.TrimSpace(id.DOI))
		if key == "" {
			key = strings.TrimSpace(id.URL)
		}
		if key == "" {
			if reqURL == "" {
				skipped++
				continue
			}
			key = fmt.Sprintf("%s#%d", reqURL, i)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		ents = append(ents, storage.RawEntry{RecordID: key, Body: []byte(it)})
	}
	return ents, skipped, nil
}

// SimpanCrossref = S5: simpan body mentah Crossref SEBELUM parse. store nil /
// journalID ≤ 0 = konteks staging absen → no-op (test lama tanpa S5 tetap
// jalan). Gagal simpan = log jujur, fetch TETAP jalan (jaring pengaman boleh
// lemah asal terlihat — data primer tak boleh gugur gara-gara staging).
func SimpanCrossref(store *storage.Store, journalID int64, reqURL string,
	body []byte, logf func(string, ...any)) {
	if store == nil || journalID <= 0 {
		return
	}
	ents, skipped, err := CrossrefItems(body, reqURL)
	if err != nil {
		if logf != nil {
			logf("[raw] j%d crossref %s: body tak terpecah (%v) — tanpa baris raw (jujur)",
				journalID, reqURL, err)
		}
		return
	}
	if skipped > 0 && logf != nil {
		logf("[raw] j%d crossref: %d item tanpa doi/url & tanpa reqURL — dilewati (jujur)",
			journalID, skipped)
	}
	if len(ents) == 0 {
		return
	}
	if _, err := store.SaveRawCrossref(journalID, ents, time.Now()); err != nil && logf != nil {
		logf("[raw] j%d crossref %s: simpan %d entri GAGAL: %v (jujur — fetch tetap jalan)",
			journalID, reqURL, len(ents), err)
	}
}
