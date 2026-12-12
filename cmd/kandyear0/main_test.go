package main

import "testing"

// ── Opsi B (approve user 12 Des 2026): klasifikasi dampak tahun-riil issue
// thd window jurnal — bahan keputusan A (dokumentasi) vs C2 (fix). ──

// TestKlasifikasi — 0 = parser gagal (tanpa_tahun); dalam [ws..we] =
// DALAM WINDOW (ancaman is_complete); di luar = arsip lama (luar_window);
// batas ws/we tetap dianggap dalam.
func TestKlasifikasi(t *testing.T) {
	cases := []struct {
		thn    int
		ws, we int64
		want   string
	}{
		{0, 2024, 2026, "tanpa_tahun"},     // parser gagal
		{2025, 2024, 2026, "dalam_window"}, // tahun di tengah window
		{2024, 2024, 2026, "dalam_window"}, // batas bawah
		{2026, 2024, 2026, "dalam_window"}, // batas atas
		{2019, 2024, 2026, "luar_window"},  // arsip jauh
		{2027, 2024, 2026, "luar_window"},  // lewat anchor
	}
	for _, c := range cases {
		if got := klasifikasi(c.thn, c.ws, c.we); got != c.want {
			t.Errorf("klasifikasi(%d,[%d..%d]) = %q — mau %q",
				c.thn, c.ws, c.we, got, c.want)
		}
	}
}
