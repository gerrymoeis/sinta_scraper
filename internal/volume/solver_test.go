package volume

import (
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== solver_test.go — C3b-C wire solver anti-WAF ke stage volume (E6) ====
//
// Gerbang identik corpus (E7g) & ojs (E5): jalur normal (SolverMode=false)
// TIDAK PERNAH menyentuh solver walau 403; SolverMode=true → 403/468 SAJA →
// solver; status lain → GetPlain murni; solver gagal → balasan 403 jujur.
// Katalis E6 (fakta run 18 Des): 23/24 home OJS kena 403 permanen tanpa
// solver → archive mustahil → issue_url mustahil (naik 0 dari baseline).

// mockSolver = SolverGetter tiruan: panggilan → body/status tetap.
type mockSolver struct {
	hits   int
	body   string
	status int
	err    error
}

func (m *mockSolver) Get(_, _ string) ([]byte, int, error) {
	m.hits++
	return []byte(m.body), m.status, m.err
}

// TestGetRetrySolverGate — gerbang getRetry stage volume (6 subtest pola E5).
func TestGetRetrySolverGate(t *testing.T) {
	const u = "https://j12.test/index.php/j12"

	newCfg := func(st int, body string) (StageConfig, *mockSolver) {
		m := &fakeGetter{responses: map[string]fakeResp{
			u: {body: []byte(body), status: st, final: u},
		}}
		sol := &mockSolver{body: "SOLVED", status: 200}
		return StageConfig{Client: m, Solver: sol, RetryDelay: 0}, sol
	}

	t.Run("mode-mati-403-tanpa-solver", func(t *testing.T) {
		cfg, sol := newCfg(403, "challenge")
		_, st, _, _ := getRetry(cfg, u, "")
		if st != 403 {
			t.Errorf("status = %d — mau 403 (jalur normal tanpa solver)", st)
		}
		if sol.hits != 0 {
			t.Errorf("solver dipanggil %d× — mau 0", sol.hits)
		}
	})

	t.Run("mode-aktif-403-solver-menang", func(t *testing.T) {
		cfg, sol := newCfg(403, "challenge")
		cfg.SolverMode = true
		b, st, _, err := getRetry(cfg, u, "")
		if err != nil || st != 200 || string(b) != "SOLVED" {
			t.Fatalf("b/st/err = %q/%d/%v — mau hasil solver 200", b, st, err)
		}
		if sol.hits != 1 {
			t.Errorf("solver hits = %d — mau 1", sol.hits)
		}
	})

	t.Run("mode-aktif-safeline-468", func(t *testing.T) {
		cfg, sol := newCfg(468, "safeline")
		cfg.SolverMode = true
		_, st, _, _ := getRetry(cfg, u, "")
		if st != 200 || sol.hits != 1 {
			t.Errorf("st/hits = %d/%d — mau 200/1 (468 = WAF SafeLine)", st, sol.hits)
		}
	})

	t.Run("mode-aktif-200-tanpa-solver", func(t *testing.T) {
		cfg, sol := newCfg(200, "halaman normal")
		cfg.SolverMode = true
		b, st, _, _ := getRetry(cfg, u, "")
		if st != 200 || string(b) != "halaman normal" || sol.hits != 0 {
			t.Errorf("st/b/hits = %d/%q/%d — mau 200/normal/0 (host normal = GetPlain murni)",
				st, b, sol.hits)
		}
	})

	t.Run("mode-aktif-404-tanpa-solver", func(t *testing.T) {
		cfg, sol := newCfg(404, "tidak ada")
		cfg.SolverMode = true
		_, st, _, _ := getRetry(cfg, u, "")
		if st != 404 || sol.hits != 0 {
			t.Errorf("st/hits = %d/%d — mau 404/0 (404 = bukan WAF)", st, sol.hits)
		}
	})

	t.Run("mode-aktif-solver-gagal-jujur", func(t *testing.T) {
		cfg, sol := newCfg(403, "challenge")
		cfg.SolverMode = true
		sol.body, sol.status = "masih 403", 403
		_, st, _, _ := getRetry(cfg, u, "")
		if st != 403 {
			t.Errorf("st = %d — mau 403 jujur (solve gagal)", st)
		}
	})
}

// TestStageVolumeHome403SolverSelamatkan — integrasi E6: home OJS 403 (WAF)
// → SolverMode aktif → solver kirim home+archive → TOC jalan → source=ojs +
// issue_url TERISI (bukti solver menyelamatkan jalur archive; tanpa solver =
// crossref-only, issue_url kosong — TestStageVolumeHome403CrossrefOnly).
func TestStageVolumeHome403SolverSelamatkan(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "vol.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	base := "https://j12.test/index.php/j12"
	seedVolume(t, st, 12, "ojs", base, "2442-3084")

	g := &fakeGetter{responses: map[string]fakeResp{
		// Home SELALU 403 (WAF) — solver yg menyelamatkan.
		base: {body: []byte("forbidden"), status: 403, final: base},
		base + "/issue/archive": {
			body: archivePage(base, [][2]string{
				{base + "/issue/view/2", "Vol. 7 No. 2 (Juli 2026)"},
				{base + "/issue/view/1", "Vol. 7 No. 1 (Januari 2026)"},
			}, ""),
			status: 200, final: base + "/issue/archive",
		},
		crossrefURL("24423084"): {
			body: crossrefBody(
				crItem(7, 2, 2026, 5), crItem(7, 1, 2026, 1), crItem(6, 2, 2025, 8)),
			status: 200, final: crossrefURL("24423084"),
		},
		base + "/issue/view/2": {body: tocPage(3), status: 200, final: base + "/issue/view/2"},
		base + "/issue/view/1": {body: tocPage(2), status: 200, final: base + "/issue/view/1"},
	}}
	sol := &mockSolver{body: string(homeDgnArchive(base)), status: 200}

	rep, err := RunVolumeStage(st, StageConfig{Client: g, Solver: sol, SolverMode: true, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunVolumeStage: %v", err)
	}
	if !rep.Verified {
		t.Fatalf("Verified=false: %s", rep.VerifyMsg)
	}
	if rep.Processed != 1 {
		t.Errorf("processed = %d — mau 1 (solver menyelamatkan home 403)", rep.Processed)
	}
	if sol.hits != 1 {
		t.Errorf("solver hits = %d — mau 1 (tepat home 403; archive/TOC/crossref 200 tanpa solver)", sol.hits)
	}
	v, ok, err := st.VolumeStats(12)
	if err != nil || !ok {
		t.Fatalf("VolumeStats: %v ok=%v", err, ok)
	}
	if v.Source != "ojs" || !v.IsComplete {
		t.Errorf("source=%q complete=%v — mau ojs/true (archive jalan, bukan crossref-only)",
			v.Source, v.IsComplete)
	}
	if !strings.Contains(v.IssuesJSON, `"issue_url":"`) {
		t.Errorf("issues tanpa issue_url: %s — mau terisi (jalur archive via solver)", v.IssuesJSON)
	}
	if strings.Contains(v.ProvenanceJSON, `"home_status":403`) {
		t.Errorf("provenance tak boleh klaim home_status=403 bila solver menang: %s", v.ProvenanceJSON)
	}
}
