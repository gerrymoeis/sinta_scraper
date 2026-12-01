package main

// ==== test oaprobe — parse pointer PDF + klasifikasi + pernyataan kuat ====

import (
	"os"
	"strings"
	"testing"

	"sinta-scraper/internal/corpus"
)

const ojsView = `<!DOCTYPE html><html><head>
	<title>Jurnal Contoh Vol 1 No 1</title>
	<meta name="citation_pdf_url" content="/index.php/contoh/article/download/101/88"/>
	</head><body>
	<a href="/index.php/contoh/article/view/101">Detail</a>
	<a href="/index.php/contoh/article/download/101/88">PDF</a>
	<a href="/index.php/contoh/about">About</a>
	</body></html>`

// TestPointersOf — meta menang (urut keandalan) + anchor galley + resolve absolut.
func TestPointersOf(t *testing.T) {
	ptrs := pointersOf("https://j.test/index.php/contoh/article/view/101", []byte(ojsView))
	if len(ptrs) < 2 {
		t.Fatalf("pointers = %d — mau ≥2 (meta+anchor)", len(ptrs))
	}
	if ptrs[0].via != "meta" || !strings.Contains(ptrs[0].url, "/download/101/88") {
		t.Errorf("ptr[0] = %+v — mau meta /download/101/88", ptrs[0])
	}
	if !strings.HasPrefix(ptrs[0].url, "https://j.test/") {
		t.Errorf("resolve = %q — mau absolut", ptrs[0].url)
	}
	if ptrs[1].via != "anchor" {
		t.Errorf("ptr[1].via = %q — mau anchor", ptrs[1].via)
	}
}

// TestFindPDFLinkSkor — nav link tanpa skor tak menang; tombol PDF menang.
func TestFindPDFLinkSkor(t *testing.T) {
	html := `<a href="/about">About</a><a href="/index.php/k/article/view/9">Detail</a>` +
		`<a href="/unduh/12.pdf">Simpan</a>`
	u, ok := findPDFLink("https://j.test/index.php/k/article/view/9", []byte(html))
	if !ok || !strings.HasSuffix(u, "/unduh/12.pdf") {
		t.Errorf("findPDFLink = %q,%v — mau /unduh/12.pdf", u, ok)
	}
}

// TestFindPDFLinkAmbang — anchor skor <4 (nav biasa) → tolak (jujur).
func TestFindPDFLinkAmbang(t *testing.T) {
	html := `<a href="/index.php/k/article/view/9">Detail</a>`
	if _, ok := findPDFLink("https://j.test/", []byte(html)); ok {
		t.Error("anchor article/view tanpa teks PDF tak boleh lolos ambang")
	}
}

// TestEmbedDanParam — iframe .pdf + param ?file= (URL-encoded).
func TestEmbedDanParam(t *testing.T) {
	if u, ok := findEmbedPDF("https://j.test/a", []byte(`<iframe src="/pdf/x.pdf"></iframe>`)); !ok || !strings.HasSuffix(u, "/pdf/x.pdf") {
		t.Errorf("embed = %q,%v", u, ok)
	}
	if u, ok := findViewerParam("https://j.test/a", []byte(`viewer.html?file=%2Fart%2F1.pdf`)); !ok || !strings.HasSuffix(u, "/art/1.pdf") {
		t.Errorf("param = %q,%v", u, ok)
	}
}

// TestIsPDF — magic byte offset 0.
func TestIsPDF(t *testing.T) {
	if !isPDF([]byte("%PDF-1.7\n...")) || isPDF([]byte("<html>")) {
		t.Error("isPDF = prefix %PDF saja")
	}
}

// TestClassifyHTMLTitle — judul login → restricted · langganan → paid · netral → "".
func TestClassifyHTMLTitle(t *testing.T) {
	if s, _ := classifyHTMLTitle([]byte(`<title>Silahkan Login untuk Akses</title>`)); s != corpus.OARestricted {
		t.Errorf("judul login → %q, mau restricted", s)
	}
	if s, _ := classifyHTMLTitle([]byte(`<title>Berlangganan Jurnal Ini</title>`)); s != corpus.OAPaid {
		t.Errorf("judul langganan → %q, mau paid", s)
	}
	if s, _ := classifyHTMLTitle([]byte(`<title>Vol 1 No 1 (2024)</title>`)); s != "" {
		t.Errorf("judul netral → %q, mau kosong (unknown jujur)", s)
	}
}

// TestStrongStatement — pernyataan ≥10 kata kuat; label menu lemah ditahan.
func TestStrongStatement(t *testing.T) {
	// Baris panjang (≥10 kata dgn baris berikut — pola evidenceAround).
	free := `<p>Jurnal ini menerapkan kebijakan akses terbuka, sehingga seluruh` +
		` artikel dapat diunduh gratis oleh pembaca tanpa biaya apa pun sama sekali.</p>`
	if s, _ := strongStatement([]byte(free)); s != corpus.OAFree {
		t.Errorf("pernyataan akses-terbuka → %q, mau free", s)
	}
	// "OPEN ACCESS STATEMENT" sbg label sidebar = LEMAH (fakta smoke C7-a) → "".
	if s, _ := strongStatement([]byte(`<h3>OPEN ACCESS STATEMENT</h3>`)); s != "" {
		t.Errorf("label menu lemah → %q, mau kosong", s)
	}
}

// TestBatchPath — artefak per putaran: urut & dapat dibaca ulang.
func TestBatchPath(t *testing.T) {
	if got := batchPath("data/oaprobe-f2.json", 7); got != "data/oaprobe-f2-batch007.json" {
		t.Errorf("batchPath = %q", got)
	}
}

// TestLoadDone — inti R1: (a) id dari artefak FINAL masuk done (termasuk
// hasil unknown — anti-loop terhadap 403-WAF), (b) file .tmp DIABAIKAN
// (crash di tengah apply → diprobe ulang, tak pernah dianggap selesai),
// (c) nomor putaran lanjut dari indeks maksimum (tak menimpa bukti lama).
func TestLoadDone(t *testing.T) {
	dir := t.TempDir()
	base := dir + "/oaprobe-f2.json"
	mk := func(name, body string) {
		if err := os.WriteFile(dir+"/"+name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("oaprobe-f2-batch001.json", `[{"article_id":11,"oa_status":"free"},{"article_id":12,"oa_status":"unknown"}]`)
	mk("oaprobe-f2-batch003.json", `[{"article_id":31,"oa_status":"unknown"}]`)
	mk("oaprobe-f2-batch002.json.tmp", `[{"article_id":99,"oa_status":"free"}]`) // crash → abaikan

	done, next, err := loadDone(base)
	if err != nil {
		t.Fatalf("loadDone: %v", err)
	}
	for _, id := range []int64{11, 12, 31} {
		if !done[id] {
			t.Errorf("id %d harus di-done (termasuk unknown — anti-loop)", id)
		}
	}
	if done[99] {
		t.Error("id 99 dari .tmp tak boleh di-done (harus diprobe ulang)")
	}
	if next != 4 {
		t.Errorf("next = %d — mau 4 (max batch003 + 1, jangan timpa bukti)", next)
	}
}

// TestWafFailure — klasifikasi note (vokabular probe.go): halaman view tak
// pernah terbaca → GAGAL (layak diulang); halaman terbaca / status terminal
// non-WAF → TUNTAS (jangan diulang).
func TestWafFailure(t *testing.T) {
	gagal := []string{
		"view HTTP 403",
		"view HTTP 468",
		"view: GET https://doi.org/10.x/y (hybrid): status 403",
		"view: challenge doi.org: solver gagal: solve timeout done in 60s",
		"view: challenge doi.org: solver gagal: browser process exited",
		"view: Get \"https://j.test/a\": dial tcp: i/o timeout",
	}
	beres := []string{
		"",
		"tanpa pointer PDF & tanpa pernyataan kuat (jujur — tetap unknown)",
		"view HTTP 404",
		"view HTTP 500",
	}
	for _, n := range gagal {
		if !wafFailure(n) {
			t.Errorf("wafFailure(%q) = false — harus GAGAL (diulang)", n)
		}
	}
	for _, n := range beres {
		if wafFailure(n) {
			t.Errorf("wafFailure(%q) = true — harus TUNTAS (jangan diulang)", n)
		}
	}
}

// TestLoadWAFState — fase-2b: NOTE TERAKHIR per id yang menang (perbaikan
// 30 Nov 2026, doc 44 §5). kandidat = halaman view belum pernah terbaca;
// probed = halaman terbaca & diperiksa jujur; .tmp diabaikan; filter hanya
// kandidat yg BELUM tuntas.
func TestLoadWAFState(t *testing.T) {
	dir := t.TempDir()
	base := dir + "/oaprobe-f2.json"
	mk := func(name, body string) {
		if err := os.WriteFile(dir+"/"+name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("oaprobe-f2-batch001.json", `[
		{"article_id":11,"oa_status":"unknown","note":"view HTTP 403"},
		{"article_id":12,"oa_status":"unknown","note":"view HTTP 468"},
		{"article_id":13,"oa_status":"free","note":""},
		{"article_id":14,"oa_status":"unknown","note":"tanpa pointer PDF & tanpa pernyataan kuat (jujur — tetap unknown)"},
		{"article_id":15,"oa_status":"unknown","note":"view HTTP 403"},
		{"article_id":16,"oa_status":"unknown","note":"view HTTP 404"}
	]`)
	// Putaran lanjut: id11 GAGAL LAGI (view tak terbaca → TETAP kandidat —
	// inilah inti perbaikannya); id15 BERES (view terbaca → keluar kandidat
	// walau catatan lamanya 403 — bukti "note terakhir menang").
	mk("oaprobe-f2-batch002.json", `[
		{"article_id":11,"oa_status":"unknown","note":"view: GET https://x/a (hybrid): status 403"},
		{"article_id":15,"oa_status":"free","note":""}
	]`)
	// Crash di tengah → abaikan.
	mk("oaprobe-f2-batch003.json.tmp", `[{"article_id":99,"oa_status":"unknown","note":"view HTTP 403"}]`)

	w, err := loadWAFState(base)
	if err != nil {
		t.Fatalf("loadWAFState: %v", err)
	}
	if !w.cand[11] || !w.cand[12] {
		t.Errorf("id 403/468 yg msh gagal harus jadi kandidat: %v", w.cand)
	}
	if w.probed[11] {
		t.Error("id 11 masih gagal (note terakhir = view tak terbaca) — tak boleh probed, itu yg dulu mengunci 673 id")
	}
	if !w.probed[15] {
		t.Error("id 15 note terakhir = sukses → harus probed walau catatan lamanya 403 (note terakhir menang)")
	}
	if w.cand[13] || w.cand[14] || w.cand[16] || w.cand[99] {
		t.Errorf("keputusan/‘tanpa pointer’/404/.tmp tak boleh jadi kandidat: %v", w.cand)
	}
	if w.probed[12] {
		t.Error("id 12 belum pernah tuntas — tak boleh probed")
	}

	// filter: nil = lepas; mode WAF = kandidat ∧ ¬tuntas.
	all := []target{{id: 11}, {id: 12}, {id: 14}, {id: 15}}
	if got := filterWAFIDs(all, nil); len(got) != 4 {
		t.Errorf("filter nil = %d target, mau 4 (tanpa filter)", len(got))
	}
	got := filterWAFIDs(all, w)
	if len(got) != 2 || got[0].id != 11 || got[1].id != 12 {
		t.Errorf("filter waf = %+v, mau hanya [11 12] (14 bukan kandidat, 15 sudah tuntas)", got)
	}
}
