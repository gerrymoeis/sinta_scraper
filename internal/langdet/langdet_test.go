package langdet

import "testing"

// ── Test aturan label bahasa N14 (kontrak spek v2.1 §S4 butir 3 — aturan
// identik freeze N14): kedua abstrak >50 → deteksi masing-masing; {en,id} →
// mixed; sama → nilai itu; hanya satu abstrak → deteksi itu; gagal/pendek →
// judul; hasil di luar en/id → other; benar-benar gagal → unknown. ──

func TestCombineAturanN14(t *testing.T) {
	S := func(ada bool, label string) Slot { return Slot{Ada: ada, Label: label} }
	for _, c := range []struct {
		name          string
		en, id, judul Slot
		want          string
	}{
		// dua abstrak terbentuk → aturan gabung
		{"dua abstrak en+id → mixed", S(true, "en"), S(true, "id"), S(false, ""), "mixed"},
		{"dua abstrak id+en → mixed", S(true, "id"), S(true, "en"), S(false, ""), "mixed"},
		{"dua abstrak en+en → en", S(true, "en"), S(true, "en"), S(false, ""), "en"},
		{"dua abstrak id+id → id", S(true, "id"), S(true, "id"), S(false, ""), "id"},
		{"dua abstrak en+fr → other", S(true, "en"), S(true, "fr"), S(false, ""), "other"},
		// hanya satu abstrak → deteksi itu
		{"hanya abstrak en → en", S(true, "en"), S(false, ""), S(false, ""), "en"},
		{"hanya abstrak id → id", S(false, ""), S(true, "id"), S(false, ""), "id"},
		{"hanya abstrak fr → other (di luar en/id)", S(true, "fr"), S(false, ""), S(false, ""), "other"},
		// deteksi abstrak gagal (exception) → slot gugur, sisa yang valid dipakai
		{"abstrak en gagal deteksi, id sukses → id", S(true, ""), S(true, "id"), S(false, ""), "id"},
		// kedua abstrak gagal/pendek → judul
		{"kedua abstrak gagal → judul en", S(true, ""), S(true, ""), S(true, "en"), "en"},
		{"abstrak pendek semua → judul id", S(false, ""), S(false, ""), S(true, "id"), "id"},
		{"abstrak pendek, judul fr → other", S(false, ""), S(false, ""), S(true, "fr"), "other"},
		// benar-benar gagal → unknown
		{"tak ada kandidat sama sekali → unknown", S(false, ""), S(false, ""), S(false, ""), "unknown"},
		{"judul pun gagal deteksi → unknown", S(false, ""), S(false, ""), S(true, ""), "unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Combine(c.en, c.id, c.judul); got != c.want {
				t.Errorf("Combine(%+v,%+v,%+v) = %q — mau %q",
					c.en, c.id, c.judul, got, c.want)
			}
		})
	}
}

// TestKandidat — abstrak lolos hanya bila >50 karakter (setelah trim, hitung
// rune — spek butir 4: <50 char → unknown, jadi kandidat tak boleh terbentuk);
// judul ikut batch hanya bila nol abstrak terbentuk (fallback "gagal → judul").
func TestKandidat(t *testing.T) {
	panjang := func(r rune, n int) string {
		b := make([]rune, n)
		for i := range b {
			b[i] = r
		}
		return string(b)
	}
	for _, c := range []struct {
		name       string
		en, id, tk string
		wantSlot   []string // teks kandidat urut (EN, ID, judul) — kosong = nol kandidat
	}{
		{
			"dua abstrak panjang → dua slot, judul tidak ikut",
			panjang('e', 60), panjang('i', 60), "Judul Pendek",
			[]string{panjang('e', 60), panjang('i', 60)},
		},
		{
			"abstrak EN saja → satu slot",
			panjang('e', 60), "", "Judul Pendek",
			[]string{panjang('e', 60)},
		},
		{
			"abstrak pendek semua → judul jadi slot",
			"pendek", "juga pendek", "Judul Artikel Panjang Sekali Untuk Pengujian Kandidat S4",
			[]string{"Judul Artikel Panjang Sekali Untuk Pengujian Kandidat S4"},
		},
		{
			"semua kosong → nol slot (unknown tanpa Python)",
			"", "", "",
			nil,
		},
		{
			"abstrak <50 + judul <50 → nol slot",
			"dua puluh char aneh", "tiga puluh char aneh!!", "judul pendek",
			nil,
		},
		{
			"whitespace tak dihitung — trim dulu baru ukur",
			"   \n\t  ", panjang('i', 60), "x",
			[]string{panjang('i', 60)},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Kandidat(c.en, c.id, c.tk)
			if len(got) != len(c.wantSlot) {
				t.Fatalf("Kandidat() = %d slot %q — mau %d slot %q",
					len(got), got, len(c.wantSlot), c.wantSlot)
			}
			for i := range got {
				if got[i] != c.wantSlot[i] {
					t.Errorf("slot[%d] = %q — mau %q", i, got[i], c.wantSlot[i])
				}
			}
		})
	}
}
