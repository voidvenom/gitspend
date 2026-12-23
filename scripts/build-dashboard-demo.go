//go:build ignore

// Run from the repository root with: make site
// Generate the public demo and the standalone preview from the dashboard's source and synthetic sessions.
package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/voidvenom/gitspend/internal/model"
	"github.com/voidvenom/gitspend/internal/report"
	"github.com/voidvenom/gitspend/internal/waste"
)

const toolbar = `    <section class="demo-toolbar" aria-label="Demo controls" data-i18n-attr="aria-label:a11y.demo_controls">
      <div class="demo-toolbar-main">
        <h2 data-i18n="demo.title">Demo</h2>
        <p class="panel-note" id="demo-plan-details" data-i18n="demo.plan_free_desc">Synthetic 30-day dataset. Core includes scanning, attribution, waste, and dashboard.</p>
        <nav aria-label="Demo links" data-i18n-attr="aria-label:a11y.demo_nav">
          <a href="#branch-review" data-i18n="demo.link_budget">Branch budget</a>
          <a href="#daily-chart-stage" data-i18n="demo.link_daily">Daily spend</a>
          {{back}}
        </nav>
      </div>
      <label class="demo-plan-wrap" for="demo-plan-mode">
        <span data-i18n="demo.plan_label">Plan</span>
        <select id="demo-plan-mode">
          <option value="free" data-i18n="demo.plan_free_opt">Free · Core</option>
          <option value="monthly" data-i18n="demo.plan_monthly_opt">Pro · $9/mo</option>
          <option value="once" data-i18n="demo.plan_once_opt">Pro · $29 once</option>
        </select>
      </label>
    </section>

`

type demoBranch struct {
	repo string
	name string
}

func sampleSessions(firstDay time.Time) []model.Session {
	branches := []demoBranch{
		{repo: "checkout", name: "feat/saved-cards"},
		{repo: "payments-api", name: "fix/retry-webhooks"},
		{repo: "payments-api", name: "feat/refunds"},
		{repo: "storefront", name: "feat/search"},
		{repo: "storefront", name: "fix/mobile-cart"},
		{repo: "billing-worker", name: "feat/monthly-statements"},
		{repo: "design-system", name: "feat/theme-tokens"},
		{repo: "ops-console", name: "fix/cache-headers"},
	}
	agents := []struct {
		id    model.AgentType
		model string
	}{
		{id: model.AgentClaude, model: "claude-sonnet-4-6"},
		{id: model.AgentCodex, model: "gpt-5.3-codex"},
		{id: model.AgentOpenCode, model: "deepseek-v3.2"},
		{id: model.AgentGemini, model: "gemini-3-flash-preview"},
	}
	random := rand.New(rand.NewPCG(2026, 1214))
	var sessions []model.Session
	for day := range 30 {
		count := 2 + random.IntN(5)
		if (day+2)%7 < 2 {
			count = 1 + random.IntN(2)
		}
		for index := range count {
			branch := branches[random.IntN(len(branches))]
			agent := agents[(day+index)%len(agents)]
			duration := time.Duration(10+random.IntN(38)) * time.Minute
			start := firstDay.AddDate(0, 0, day).Add(time.Duration(8+index) * time.Hour)
			s := model.Session{
				ID: fmt.Sprintf("sample-%02d-%d", day+1, index+1), Agent: agent.id,
				RepoName: branch.repo, GitBranch: branch.name, PrimaryModel: agent.model,
				StartTime: start, EndTime: start.Add(duration), DurationMs: duration.Milliseconds(),
				CostUSD: float64(110+random.IntN(720)) / 100, CostSource: "estimated",
				LinesAdded: 40 + random.IntN(135), LinesRemoved: 2 + random.IntN(22),
				FilesChanged: 1 + random.IntN(6), Commits: 1,
				TurnCount: 8 + random.IntN(21),
				Tokens: model.TokenUsage{
					Input: int64(55000 + random.IntN(95000)), Output: int64(7500 + random.IntN(32000)),
					CacheRead: int64(90000 + random.IntN(155000)),
				},
			}
			switch roll := random.IntN(15); {
			case roll == 0:
				s.LinesAdded, s.LinesRemoved, s.FilesChanged, s.Commits = 0, 0, 0, 0
			case roll == 1:
				s.ToolErrorCount, s.MaxErrorStreak = 10, 5
			case roll == 2:
				s.Tokens.Input, s.Tokens.CacheRead = 230000, 30000
			case roll == 3:
				s.CompactionCount, s.AbortedCount = 2, 2
			}
			sessions = append(sessions, s)
		}
	}

	for i, cost := range []float64{12.5, 7.5} {
		agent := agents[i]
		start := firstDay.AddDate(0, 0, 29).Add(time.Duration(10+i*4) * time.Hour)
		sessions = append(sessions, model.Session{
			ID: fmt.Sprintf("checkout-sample-%d", i+1), Agent: agent.id,
			RepoName: "checkout", GitBranch: "feat/express-pay", PrimaryModel: agent.model,
			StartTime: start, EndTime: start.Add(35 * time.Minute), DurationMs: (35 * time.Minute).Milliseconds(),
			CostUSD: cost, CostSource: "estimated", LinesAdded: 120, LinesRemoved: 5,
			TurnCount: 19, FilesChanged: 3, Commits: 1,
			Tokens: model.TokenUsage{Input: 120000, Output: 18000, CacheRead: 220000},
		})
	}
	waste.Analyze(sessions)
	return sessions
}

func replace(source, before, after string) string {
	if strings.Count(source, before) != 1 {
		log.Fatalf("expected a single demo injection point for %q", before)
	}
	return strings.Replace(source, before, after, 1)
}

func read(name string) string {
	content, err := os.ReadFile(filepath.Join("internal", "web", "static", name))
	if err != nil {
		log.Fatal(err)
	}
	return string(content)
}

func write(path, body string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		log.Fatal(err)
	}
}

func cspHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func main() {
	const styleLink = `<link rel="stylesheet" href="./app.css" />`
	const i18nLink = `<script src="./i18n.js" defer></script>`
	const scriptLink = `<script src="./app.js" defer></script>`
	const demoDir = "web-landing/demo"

	firstDay := time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC)
	sessions := sampleSessions(firstDay)
	summary := report.BuildSummary(sessions, 30, firstDay, nil)
	summary.GeneratedAt = firstDay.AddDate(0, 0, 29).Add(20 * time.Hour)
	demo, err := json.Marshal(struct {
		Summary  model.ScanSummary `json:"summary"`
		Sessions []model.Session   `json:"sessions"`
	}{Summary: summary, Sessions: sessions})
	if err != nil {
		log.Fatal(err)
	}

	html, css, i18n, js := read("index.html"), read("app.css"), read("i18n.js"), read("app.js")
	const banner = "<!-- Generated by scripts/build-dashboard-demo.go. Edit the dashboard source under internal/web/static. -->"
	html = replace(html, "<!DOCTYPE html>", "<!DOCTYPE html>\n"+banner)
	html = replace(html, "gitspend — Local AI Spend", "AI Coding Cost Dashboard Demo | gitspend")
	html = replace(html, `data-i18n="chip.local">Local · metadata-only<`, `data-i18n="chip.demo">Demo data<`)
	html = replace(html, `    <section class="filter-bar"`, toolbar+`    <section class="filter-bar"`)
	html = replace(html, i18nLink, `<script type="application/json" id="dashboard-demo-data">`+string(demo)+"</script>\n  "+i18nLink)

	public := replace(html, "{{back}}", `<a href="../#pricing" data-static-i18n="nav.pricing">Pricing</a>
          <a href="../#install" data-static-i18n="nav.install">Install</a>
          <a href="../" data-i18n="demo.link_back">← gitspend</a>`)
	public = replace(public, `id="review-scope">Select a branch, or run <code>`,
		`id="review-scope" data-static-i18n="review.scope">Select a branch, or run <code data-i18n-slot="cmd">`)
	public = replace(public, styleLink, `<link rel="canonical" href="https://gitspend.dev/demo/" />
  <meta name="description" content="Explore 30 days of sample AI coding costs. Filter by repository, compare branches and try a budget without installing the CLI or uploading logs." />
  <meta property="og:type" content="website" />
  <meta property="og:title" content="AI Coding Cost Dashboard Demo | gitspend" />
  <meta property="og:description" content="Explore sample AI spend by repository and branch, investigate retries and test a budget." />
  <meta property="og:url" content="https://gitspend.dev/demo/" />
  <meta property="og:image" content="https://gitspend.dev/gitspend-demo.png" />
  <meta name="twitter:card" content="summary_large_image" />
  `+styleLink)
	write("dist/demo-template.html", public)
	write(filepath.Join(demoDir, "app.css"), "/* Generated by scripts/build-dashboard-demo.go. */\n"+css)
	write(filepath.Join(demoDir, "i18n.js"), "// Generated by scripts/build-dashboard-demo.go.\n"+i18n)
	write(filepath.Join(demoDir, "app.js"), "// Generated by scripts/build-dashboard-demo.go.\n"+js)

	standalone := replace(html, "          {{back}}\n", "")
	policy := "default-src 'none'; img-src data:; style-src " + cspHash(css) + "; script-src " + cspHash(i18n) + " " + cspHash(js) + "; base-uri 'none'; form-action 'none'"
	standalone = replace(standalone, styleLink, `<meta http-equiv="Content-Security-Policy" content="`+policy+`" />`+"\n  <style>"+css+"</style>")
	standalone = replace(standalone, i18nLink, "<script>"+i18n+"</script>")
	standalone = replace(standalone, scriptLink, "<script>"+js+"</script>")
	write("dist/preview-20261214/panel.html", standalone)
}
