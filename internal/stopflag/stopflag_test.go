package stopflag

import "testing"

// TestStopflagSemantik — Tahap 2e: sinyal ke-1 = Request() true (sekali
// saja) → Stopped() true; sinyal ke-2 = Request() false (di main: paksa
// exit 130); Reset() hanya utk test (repo tanpa t.Parallel → global aman).
func TestStopflagSemantik(t *testing.T) {
	defer Reset()
	Reset()
	if Stopped() {
		t.Fatal("awal: Stopped = true — mau false")
	}
	if !Request() {
		t.Error("Request pertama = false — mau true (caller cetak hint sinyal ke-1)")
	}
	if !Stopped() {
		t.Error("Stopped setelah Request = false — mau true")
	}
	if Request() {
		t.Error("Request kedua = true — mau false (sinyal ke-2 = paksa exit di main)")
	}
	Reset()
	if Stopped() {
		t.Error("setelah Reset: Stopped = true — mau false")
	}
}
