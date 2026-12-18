package ojs

import (
	"path/filepath"
	"strings"
	"testing"

	"sinta-scraper/internal/storage"
)

// ==== solver_test.go — C3b-C wire solver anti-WAF ke stage ojs (E5) ====
//
// Gerbang identik corpus (E7g): jalur normal (SolverMode=false) TIDAK PERNAH
// menyentuh solver walau 403; SolverMode=true → 403/468 SAJA → solver;
// status lain (200/404) → GetPlain murni; solver gagal → balasan 403 jujur.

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

// TestGetRetrySolverGate — gerbang getRetry stage ojs:
//  1. mode-mati + 403 → tetap 403, solver 0 panggilan (jalur normal E7g);
//  2. mode-aktif + 403 → solver menang (200);
//  3. mode-aktif + 468 (SafeLine) → solver menang;
//  4. mode-aktif + 200 → GetPlain murni, solver 0;
//  5. mode-aktif + 404 (bukan WAF) → solver 0 (gerbang 403/468 SAJA);
//  6. mode-aktif + solver gagal → 403 jujur.
func TestGetRetrySolverGate(t *testing.T) {
	const u = "https://j88.test/index.php/jurnal"

	newCfg := func(st int, body string) (StageConfig, *mockSolver) {
		m := &fakeGetter{responses: map[string]fakeResp{
			u: {body: []byte(body), status: st, final: u},
		}}
		sol := &mockSolver{body: "SOLVED", status: 200}
		return StageConfig{Client: m, Solver: sol, RetryDelay: 0}, sol
	}

	t.Run("mode-mati-403-tanpa-solver", func(t *testing.T) {
		cfg, sol := newCfg(403, "challenge")
		// Solver ADA tapi SolverMode=false (default nol).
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
			t.Errorf("st/hits = %d/%d — mau 404/0 (404 = bukan WAF, kandidat mati jujur)", st, sol.hits)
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

// TestStageOJSSolverFallback — integrasi E5: SATU jurnal dgn kandidat 403
// (WAF) → SolverMode aktif → solver kirim halaman home OJS → canonical
// resolve + fees → Resolved=1, SOURCE_RESOLVED terminal, Verified=true.
// Buktikan solver MENANG tanpa mengubah jalur normal (policy GET tetap
// GetPlain murni — solver tak dipanggil utk URL non-WAF).
func TestStageOJSSolverFallback(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "solver.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	seedJournal(t, st, 1, map[string]string{"https://j1.test/": "sinta"}, "")

	g := &fakeGetter{responses: map[string]fakeResp{
		// Kandidat SELALU 403 (WAF) — solver yg menyelamatkan.
		"https://j1.test/": {body: []byte("<html>Just a moment</html>"), status: 403, final: "https://j1.test/"},
		// Halaman policy normal200 (GetPlain murni — di belakang canonical).
		"https://j1.test/index.php/about/fees": {
			body:   []byte(feePageMillah),
			status: 200,
			final:  "https://j1.test/index.php/about/fees",
		},
	}}
	sol := &mockSolver{body: string(homeOJS(true)), status: 200}

	rep, err := RunOJSStage(st, StageConfig{Client: g, Solver: sol, SolverMode: true, RetryDelay: 0})
	if err != nil {
		t.Fatalf("RunOJSStage: %v", err)
	}
	if !rep.Verified {
		t.Errorf("Verified = false (%s), want true", rep.VerifyMsg)
	}
	if rep.Resolved != 1 || rep.FeesFound != 1 {
		t.Errorf("resolved=%d fees=%d (want 1/1) — solver gagal menyelamatkan kandidat 403",
			rep.Resolved, rep.FeesFound)
	}
	if sol.hits != 1 {
		t.Errorf("solver hits = %d — mau 1 (tepat kandidat 403; policy 200 tanpa solver)", sol.hits)
	}
	fees, err := st.AuthorFees(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fees, "9000000") {
		t.Errorf("author_fees = %q, want memuat 9000000", fees)
	}
	flags, err := st.Phase2Flags(1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(flags, FlagSourceResolved) {
		t.Errorf("flags = %q, want SOURCE_RESOLVED", flags)
	}
}
