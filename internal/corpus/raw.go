package corpus

// ==== raw.go — staging raw_* korpus (S5, spesifikasi v2.1 §S5) ====
//
// OAI: potong body ListRecords per elemen <record>…</record> → byte PERSIS
// dari respons (bukan re-serialize XML — re-parse nanti identik) + identifier
// dari parse span ITU SENDIRI (span↔record tanpa asumsi urutan halaman).

import (
	"bytes"

	"sinta-scraper/internal/storage"
)

// oaiRawEntries = body ListRecords (sudah sanitize) → entri per record. Span
// tanpa identifier / gagal parse = dilewati (record_id wajib — jujur; caller
// mencatat selisih jumlah agar kehilangan terlihat, bukan sunyi).
//
// Dedup in-batch keep-PIRTAMA (fix 15 Des 2026 — fakta run v2.1: j5/j678/
// j680/j686 identifier KEMBAR dalam 1 halaman → PK (journal_id, record_id,
// fetched_at) bentrok karena ts per-batch sama → SELURUH batch rollback =
// 0 baris raw). Konsisten dgn rawstage.CrossrefItems; isi kembar dari
// server dup = identik → keep pertama tanpa kehilangan konten.
func oaiRawEntries(clean []byte) []storage.RawEntry {
	spans := splitRecordSpans(clean)
	if len(spans) == 0 {
		return nil
	}
	ents := make([]storage.RawEntry, 0, len(spans))
	seen := make(map[string]bool, len(spans))
	for _, sp := range spans {
		id := recordIDFromSpan(sp)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ents = append(ents, storage.RawEntry{RecordID: id, Body: sp})
	}
	return ents
}

// splitRecordSpans = potong body per <record>…</record> (OAI-PMH: record tak
// bersarang; isi metadata selalu XML-escaped → <record> literal mustahil di
// body valid). Kandidat awalan wajib <record diikuti '>'/whitespace (tolak
// <records dst.). Tanpa penutup = sisa body dibuang (span jadi tak utuh →
// parse-span di bawah gagal → dilewati jujur).
func splitRecordSpans(body []byte) [][]byte {
	var out [][]byte
	open, closeTag := []byte("<record"), []byte("</record>")
	for {
		i := bytes.Index(body, open)
		if i < 0 {
			break
		}
		after := i + len(open)
		if after >= len(body) {
			break
		}
		if c := body[after]; c != '>' && c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			body = body[after:] // <recordX… bukan elemen record — lanjut cari
			continue
		}
		j := bytes.Index(body[i:], closeTag)
		if j < 0 {
			break
		}
		end := i + j + len(closeTag)
		out = append(out, body[i:end])
		body = body[end:]
	}
	return out
}

// recordIDFromSpan = parse 1 span (dibungkus dummy-root + shell ListRecords
// pola OAI) → identifier header. Dummy root WAJIB: xml.Unmarshal mengabaikan
// nama elemen root lalu mencocokkan CHILD ke field — root ListRecords langsung
// membuat <record> jadi child yang tak match (fakta: n=0 tanpa error).
// Gagal / bukan tepat 1 record / identifier kosong = "" (dilewati — bukan
// kunci kosong).
func recordIDFromSpan(sp []byte) string {
	wrap := make([]byte, 0, len(sp)+48)
	wrap = append(wrap, "<span><ListRecords>"...)
	wrap = append(wrap, sp...)
	wrap = append(wrap, "</ListRecords></span>"...)
	p, err := ParseListRecords(string(wrap))
	if err != nil || len(p.Records) != 1 {
		return ""
	}
	return p.Records[0].Identifier
}
