package ojs

// ==== S6b (approve user 18 Des 2026 — opsi B): probe-OAI-only ====
//
// Mekanisme isi journal_source_profile.oai_url TANPA menyentuh ojs_status/
// canonical/fees — HANYA fill-if-empty kolom oai_url (karantina #1: data
// valid tak boleh rusak). Pola isi = tiru S6 stage.go:480-505: (1) salinan
// garuda_oai_url (0 GET); (2) GET {canonical}/oai?verb=Identify → 200 +
// XML OAI-PMH → SetSourceOAI; permanen tanpa OAI → biarkan kosong (jujur);
// transien (0/429/5xx) → NetErr → rerun wajib. Serial = etika laju
// sederhana (47 target ≈ menit; delay T5 via client per GET).

import (
	"fmt"
	"strings"

	"sinta-scraper/internal/storage"
	"sinta-scraper/internal/stopflag"
)

// OAIReport = ringkasan jujur probe-OAI-only (exit code dari Verified).
type OAIReport struct {
	Target int // baris layak probe (canonical-ada + oai_url-kosong)
	Copied int // salinan garuda_oai_url (0 GET)
	Filled int // probe 200 + OAI-PMH → oai_url terisi
	NoOAI  int // permanen tanpa OAI (404/403/200-tanpa-PMH) → kosong (jujur)
	NetErr int // transien sisa (0/429/5xx) → rerun wajib
	OAIGET int // total GET probe

	Verified  bool
	VerifyMsg string
}

// RunOAIProbe = probe serial semua target. Error hanya utk kegagalan fatal
// (DB/target); kegagalan per-jurnal masuk kategori report → Verified jujur.
func RunOAIProbe(store *storage.Store, cfg StageConfig) (*OAIReport, error) {
	if cfg.Client == nil {
		return nil, fmt.Errorf("oai-probe: StageConfig.Client wajib (PlainGetter)")
	}
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	targets, err := store.OAITargets()
	if err != nil {
		return nil, fmt.Errorf("oai-probe: baca target: %w", err)
	}
	rep := &OAIReport{Target: len(targets)}
	logf("[oai-probe] target = %d baris (canonical-ada + oai_url-kosong; fill-if-empty)", len(targets))

	for i := range targets {
		if stopflag.Stopped() {
			break
		}
		t := &targets[i]
		if err := probeSatu(store, cfg, t, rep, logf); err != nil {
			return nil, err // DB error = fatal (pola stage)
		}
	}

	if rep.NetErr > 0 {
		rep.Verified = false
		rep.VerifyMsg = fmt.Sprintf("%d jurnal probe network-gagal (rerun wajib)", rep.NetErr)
	} else {
		rep.Verified = true
		rep.VerifyMsg = fmt.Sprintf("copied=%d filled=%d no_oai=%d (jujur — permanen tanpa OAI)",
			rep.Copied, rep.Filled, rep.NoOAI)
	}
	return rep, nil
}

// probeSatu = satu jurnal: copy garuda (0 GET) → GET probe → kategori jujur.
func probeSatu(store *storage.Store, cfg StageConfig, t *storage.OAITarget,
	rep *OAIReport, logf func(string, ...any)) error {

	// (1) salinan garuda_oai_url — TANPA GET (pola S6 stage.go:486-491).
	if t.GarudaOAI != "" {
		if err := store.SetSourceOAI(t.ID, t.GarudaOAI); err != nil {
			return fmt.Errorf("oai-probe: copy j%d: %w", t.ID, err)
		}
		rep.Copied++
		logf("[oai-probe] j%d %q: oai_url = salinan garuda_oai_url %q (tanpa GET)",
			t.ID, t.Name, t.GarudaOAI)
		return nil
	}

	// (2) GET verifikasi {canonical}/oai?verb=Identify (gerbang solver ikut
	// getRetry bila SolverMode — 403/468 → tls-client + BrowserSolve).
	base := strings.TrimRight(t.Canonical, "/")
	oaiBase := base + "/oai"
	body, st, _, _ := getRetry(cfg, oaiBase+"?verb=Identify", base)
	rep.OAIGET++
	switch {
	case st == 200 && strings.Contains(string(body), "<OAI-PMH"):
		if err := store.SetSourceOAI(t.ID, oaiBase); err != nil {
			return fmt.Errorf("oai-probe: tulis j%d: %w", t.ID, err)
		}
		rep.Filled++
		logf("[oai-probe] j%d %q: oai_url terverifikasi %q (200 + OAI-PMH)",
			t.ID, t.Name, oaiBase)
	case transien(st):
		rep.NetErr++
		logf("[oai-probe] j%d %q: probe %q status=%d transien — rerun wajib (oai_url tetap kosong)",
			t.ID, t.Name, oaiBase, st)
	default:
		rep.NoOAI++
		logf("[oai-probe] j%d %q: probe %q status=%d — biarkan oai_url kosong (jujur)",
			t.ID, t.Name, oaiBase, st)
	}
	return nil
}
