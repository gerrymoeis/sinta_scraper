package volume

import "testing"

// ── Tahap 6C (approve user 12 Des 2026): isi articles.year NULL via
// halaman issue → <title>; fallback landing → meta citation_* date.
// Parser FUNGSI MURNI (tanpa HTTP) — pola package volume. ──

// TestPageTitle — ekstrak teks <title> (multi-line dirapikan; "" bila absen).
func TestPageTitle(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"standar", `<html><head><title>Vol. 24 No. 2 (2024): Nama Jurnal</title></head><body>x</body></html>`,
			"Vol. 24 No. 2 (2024): Nama Jurnal"},
		{"multiline", "<html><head><title>\n  Vol 30 No 1 (2026): June\n</title></head></html>",
			"Vol 30 No 1 (2026): June"},
		{"atribut", `<head><title lang="id">Vol. 1 No. 1 (2020)</title></head>`,
			"Vol. 1 No. 1 (2020)"},
		{"absen", `<html><body><p>halaman tanpa judul</p></body></html>`, ""},
	}
	for _, c := range cases {
		if got := PageTitle(c.body); got != c.want {
			t.Errorf("%s: PageTitle = %q — mau %q", c.name, got, c.want)
		}
	}
}

// TestYearFromIssueTitle — 2 lapis (kurung-posisional + tahun-unik) +
// ambiguitas jujur (0) + batas tahun wajar [1900..2030].
func TestYearFromIssueTitle(t *testing.T) {
	cases := []struct {
		name  string
		title string
		want  int
	}{
		// lapis-1: tahun dalam kurung — pola OJS standar.
		{"pola-ojs", "Vol. 24 No. 2 (2024): Nama Jurnal", 2024},
		{"pola-ojs2", "Vol 30 No 1 (2026): June", 2026},
		// kurung PERTAMA menang (judul artikel boleh memuat tahun lain).
		{"kurung-pertama", "Vol. 1 No. 1 (2019): Studi Tahun 2021", 2019},
		// lapis-2: tahun unik — pola Millah (Romawi + bulan, unik dlm judul).
		{"millah", "Vol. III, No. 2, Januari 2004", 2004},
		{"akhir-tanpa-kurung", "Vol. 2 No. 1, Juni 2018.", 2018},
		// lapis-2: tahun unik di tengah judul (akhir bukan tahun).
		{"unik-tengah", "Millah 2004 Edisi Khusus", 2004},
		// jujur: >1 tahun berbeda tanpa sinyal posisi → 0 (jangan nebak).
		{"ambigu", "Studi Perbandingan 2019 dan 2021", 0},
		// jujur: di luar rentang wajar → 0.
		{"gila", "Vol. 1 No. 1 (2050): Masa Depan", 0},
		// jujur: tanpa tahun sama sekali → 0 (jatuh ke lapis-2 landing).
		{"tanpa-tahun", "Judul Artikel Biasa Saja", 0},
		{"kosong", "", 0},
	}
	for _, c := range cases {
		if got := YearFromIssueTitle(c.title); got != c.want {
			t.Errorf("%s: YearFromIssueTitle(%q) = %d — mau %d", c.name, c.title, got, c.want)
		}
	}
}

// TestYearFromLanding — meta citation_* date (urutan atribut bebas;
// whitelist urut citation_date → publication → online; di luar rentang → 0).
func TestYearFromLanding(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"citation-date", `<html><head><meta name="citation_date" content="2019/07/23"></head></html>`, 2019},
		{"content-dulu", `<meta content="2021-05-01" name="citation_date">`, 2021},
		{"publication-date", `<meta name="citation_publication_date" content="2020-12-15">`, 2020},
		{"online-fallback", `<meta name="citation_online_date" content="2018-06-01">`, 2018},
		// prioritas: citation_date menang atas online_date.
		{"prioritas", `<meta name="citation_online_date" content="2018-06-01">` +
			`<meta name="citation_date" content="2019/01/01">`, 2019},
		{"tanpa-meta", `<html><body>halaman polos</body></html>`, 0},
		{"bukan-tanggal", `<meta name="citation_date" content="in press">`, 0},
		{"di-luar-rentang", `<meta name="citation_date" content="2099/01/01">`, 0},
	}
	for _, c := range cases {
		if got := YearFromLanding([]byte(c.body)); got != c.want {
			t.Errorf("%s: YearFromLanding = %d — mau %d", c.name, got, c.want)
		}
	}
}
