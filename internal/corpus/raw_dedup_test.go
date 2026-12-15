package corpus

import "testing"

// ==== raw_test.go S5 tambahan: dedup identifier kembar dalam 1 batch ====
//
// Fakta run v2.1 15 Des 2026 (salinan frozen): j5/j678/j680/j686 —
// identifier OAI KEMBAR dalam 1 halaman (server dup / resumption overlap) →
// PK (journal_id, record_id, fetched_at) bentrok (ts per batch sama) →
// SELURUH batch rollback = 0 baris raw (34 kejadian, log jujur tapi data
// hilang — melanggar verifikasi spek "baris raw ≥ record"). Fix: dedup
// in-batch keep-PIRTAMA (konsisten dgn rawstage.CrossrefItems).

// TestOaiRawEntriesDedupKembar — 3 span: id A, id KEMBAR A, id B → 2 entri
// (keep pertama utk kembar), byte span PERTAMA yang dipertahankan.
func TestOaiRawEntriesDedupKembar(t *testing.T) {
	spanA := []byte(`<record><header><identifier>oai:j:1</identifier></header><metadata><dc:title>A</dc:title></metadata></record>`)
	spanAKembar := []byte(`<record><header><identifier>oai:j:1</identifier></header><metadata><dc:title>A-REVISI</dc:title></metadata></record>`)
	spanB := []byte(`<record><header><identifier>oai:j:2</identifier></header><metadata><dc:title>B</dc:title></metadata></record>`)

	body := append(append(append([]byte(nil), spanA...), spanAKembar...), spanB...)
	ents := oaiRawEntries(body)
	if len(ents) != 2 {
		t.Fatalf("entri = %d — mau 2 (kembar di-dedup keep-pertama)", len(ents))
	}
	if ents[0].RecordID != "oai:j:1" || ents[1].RecordID != "oai:j:2" {
		t.Errorf("kunci = %q/%q — mau oai:j:1 lalu oai:j:2", ents[0].RecordID, ents[1].RecordID)
	}
	if string(ents[0].Body) != string(spanA) {
		t.Errorf("body kembar = %q — mau span PERTAMA (keep-pertama)", string(ents[0].Body))
	}

	// Simpan ke store → tx sukses TANPA UNIQUE violation (bukti end-to-end)
	// — pola storage roundtrip; dijalankan di test storage/raw_test utk
	// integritas PK. Di sini cukup: nol entri kosong & tak ada panic.
	for i, e := range ents {
		if e.RecordID == "" || len(e.Body) == 0 {
			t.Errorf("entri[%d] kosong — record_id & body wajib terisi", i)
		}
	}
}
