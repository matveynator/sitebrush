package analytics

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func experienceEvent(view, tab string) Event {
	offset := -120
	return Event{Visitor: "1111111111111111", View: view, Sequence: 1, Path: "/", Source: "Habr", Persistent: true, Attribution: Attribution{Name: "Habr", Kind: "referral", Evidence: "referrer"}, BrowserContext: BrowserContext{Tab: tab, Language: "ru-RU", PageLanguage: "en", ClientClass: "human-likely", Timezone: "Europe/Berlin", Offset: &offset}}
}
func TestExperienceJourneyCountsSessionsAndRequiresKnownFirstSource(t *testing.T) {
	report := ExperienceReport{Recent: []SessionSummary{{
		Source: Attribution{Name: "direct-hidden"}, FirstSource: "direct", Class: "human-likely",
		Tabs: map[string][]string{"first": {"/", "/docs/"}, "second": {"/", "/docs/"}},
	}}}
	filtered := report.View(ExperienceFilter{})
	if len(filtered.Journeys) != 1 || filtered.Journeys[0].Sessions != 1 {
		t.Fatalf("same session counted twice: %+v", filtered.Journeys)
	}
	for _, insight := range filtered.Insights {
		if insight.Kind == "hidden-return" {
			t.Fatal("legacy direct source treated as known acquisition source")
		}
	}
}

func TestExperienceLegacyClientWithoutTabStillCounts(t *testing.T) {
	now := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	site := New(now)
	event := Event{
		Visitor:    "1111111111111111",
		View:       "aaaaaaaaaaaaaaaa",
		Sequence:   1,
		Path:       "/",
		Source:     "GitHub",
		Persistent: true,
		Attribution: Attribution{
			Name:     "GitHub",
			Kind:     "referral",
			Evidence: "referrer",
			Detail:   "github.com/matveynator/sitebrush",
		},
	}
	if !site.Record(event, now, 8<<20) {
		t.Fatal("legacy first view rejected")
	}
	report := site.ExperienceReport(now, 1, true).View(ExperienceFilter{})
	if report.Views != 1 || report.Sessions != 1 {
		t.Fatalf("legacy client disappeared from experience metrics: %+v", report.Measures)
	}
	if len(report.Sources) != 1 || report.Sources[0].Label != "GitHub" {
		t.Fatalf("legacy referrer missing from sources: %+v", report.Sources)
	}
	if len(report.Recent) != 1 || len(report.Recent[0].Tabs["legacy"]) != 1 {
		t.Fatalf("legacy session detail missing: %+v", report.Recent)
	}
}

func TestExperienceActivityCalendarCountsUsersAndRetainsOneYear(t *testing.T) {
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	site := New(now)
	human := experienceEvent("aaaaaaaaaaaaaaaa", "tab-human")
	if !site.Record(human, now, 8<<20) {
		t.Fatal("record human session")
	}
	bot := experienceEvent("bbbbbbbbbbbbbbbb", "tab-bot")
	bot.Visitor = "2222222222222222"
	bot.BrowserContext.ClientClass = "automation"
	botAt := now.Add(-24 * time.Hour)
	if !site.Record(bot, botAt, 8<<20) {
		t.Fatal("record automated session")
	}
	report := site.ExperienceReport(now, 7, true)
	humanActivity := report.View(ExperienceFilter{Traffic: "human"})
	if humanActivity.ActivityDays["2026-09-25"] != 1 || humanActivity.ActivityDays["2026-09-24"] != 0 {
		t.Fatalf("human activity days = %#v", humanActivity.ActivityDays)
	}
	allActivity := report.View(ExperienceFilter{Traffic: "all"})
	if allActivity.ActivityDays["2026-09-24"] != 1 || allActivity.ActivityHours["2026-09-24T12"] != 1 {
		t.Fatalf("combined day/hour activity = %#v / %#v", allActivity.ActivityDays, allActivity.ActivityHours)
	}
	oldDate := now.AddDate(0, 0, -365).Format("2006-01-02")
	retainedDate := now.AddDate(0, 0, -364).Format("2006-01-02")
	site.Experience.ActivityDays[oldDate+"\x1fhuman-likely"] = 1
	site.Experience.ActivityDays[retainedDate+"\x1fhuman-likely"] = 1
	site.pruneExperience(now)
	if _, found := site.Experience.ActivityDays[oldDate+"\x1fhuman-likely"]; found {
		t.Fatalf("activity older than one year was retained: %s", oldDate)
	}
	if site.Experience.ActivityDays[retainedDate+"\x1fhuman-likely"] != 1 {
		t.Fatalf("last retained day was pruned: %s", retainedDate)
	}
}

func TestTabAwareViewsStillPopulateLegacyTransitions(t *testing.T) {
	now := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	site := New(now)

	first := experienceEvent("aaaaaaaaaaaaaaaa", "tab-a")
	first.Path = "/"
	if !site.Record(first, now, 8<<20) {
		t.Fatal("first tab-aware view rejected")
	}

	second := experienceEvent("bbbbbbbbbbbbbbbb", "tab-a")
	second.Path = "/docs/"
	if !site.Record(second, now.Add(time.Second), 8<<20) {
		t.Fatal("second tab-aware view rejected")
	}

	report := site.Report(now.Add(time.Second), 1)
	if len(report.Transitions) != 1 || report.Transitions[0].Label != "/ → /docs/" || report.Transitions[0].Count != 1 {
		t.Fatalf("tab-aware transition missing from aggregate report: %+v", report.Transitions)
	}
}

func TestExperienceActionsTabsGoalsAndCompletion(t *testing.T) {
	now := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	site := New(now)
	site.Goals = []Goal{{Name: "Download", Kind: "action", Match: "download"}}
	event := experienceEvent("aaaaaaaaaaaaaaaa", "tab-a")
	if !site.Record(event, now, 8<<20) {
		t.Fatal("first view rejected")
	}
	event.Sequence = 2
	event.Actions = []Action{{Name: "download", Target: "/download/", Count: 1}}
	if !site.Record(event, now.Add(time.Second), 8<<20) {
		t.Fatal("action-only update rejected")
	}
	site.Record(event, now.Add(2*time.Second), 8<<20)
	second := experienceEvent("bbbbbbbbbbbbbbbb", "tab-b")
	second.Path = "/docs/"
	site.Record(second, now.Add(3*time.Second), 8<<20)
	third := experienceEvent("cccccccccccccccc", "tab-a")
	third.Path = "/features/"
	site.Record(third, now.Add(4*time.Second), 8<<20)
	site.Prune(now.Add(time.Hour))
	report := site.ExperienceReport(now.Add(time.Hour), 1, true).View(ExperienceFilter{})
	if report.Sessions != 1 || report.Views != 3 || report.Actions != 1 || report.GoalSessions != 1 || report.NextViews != 1 || report.CompletedViews != 3 || report.EndViews != 2 {
		t.Fatalf("wrong measures: %+v", report.Measures)
	}
	if report.LocalHours[14] != 1 {
		t.Fatalf("local hours: %v", report.LocalHours)
	}
	for _, session := range report.Recent {
		if len(session.Tabs["tab-b"]) != 1 || session.Tabs["tab-b"][0] != "/docs/" {
			t.Fatalf("tabs joined: %+v", session.Tabs)
		}
	}
	// Completion is idempotent across checkpoint restoration.
	encoded, _ := json.Marshal(site)
	restored := New(now)
	if err := json.Unmarshal(encoded, restored); err != nil {
		t.Fatal(err)
	}
	restored.Prune(now.Add(2 * time.Hour))
	if got := restored.ExperienceReport(now.Add(2*time.Hour), 1, true).View(ExperienceFilter{}); got.CompletedViews != 3 {
		t.Fatalf("completion counted twice: %+v", got.Measures)
	}
}
func TestExperienceSourceEvidenceAndCleaning(t *testing.T) {
	cases := []struct {
		ref            string
		campaign       Campaign
		name, evidence string
	}{
		{"https://chatgpt.com/c/private?from=answer&token=secret#fragment", Campaign{}, "ChatGPT", "referrer"},
		{"https://gemini.google.com/app/abc", Campaign{}, "Gemini", "referrer"},
		{"https://www.google.com/search?q=sitebrush", Campaign{}, "Google", "referrer"},
		{"https://google.com.attacker.example/path?q=1", Campaign{}, "google.com.attacker.example", "referrer"},
		{"", Campaign{Source: "telegram", Name: "launch"}, "Telegram", "utm"},
		{"", Campaign{Google: true}, "Google Ads", "click-parameter"},
		{"https://site.example/page", Campaign{}, "site.example", "referrer"},
	}
	for _, test := range cases {
		actual := SourceAttribution(test.campaign, test.ref, "site.example")
		if actual.Name != test.name || actual.Evidence != test.evidence || strings.Contains(actual.Detail, "secret") || strings.Contains(actual.Detail, "fragment") {
			t.Fatalf("attribution %+v", actual)
		}
	}
	chatGPT := SourceAttribution(Campaign{}, "https://chatgpt.com/c/private?from=answer&token=secret#fragment", "site.example")
	if chatGPT.Detail != "https://chatgpt.com/c/private?from=answer" {
		t.Fatalf("precise safe referrer = %q", chatGPT.Detail)
	}
	unknown := SourceAttribution(Campaign{}, "https://example.org/news?id=42&session=private", "site.example")
	if unknown.Detail != "https://example.org/news?id=42" {
		t.Fatalf("unknown referrer detail = %q", unknown.Detail)
	}
	if safe := SafeReferrer("https://user:password@example.org/news?mode=feed&token=private#section"); safe != "https://example.org/news?mode=feed" {
		t.Fatalf("safe referrer = %q", safe)
	}
	if safe := SafeReferrer("ftp://example.org/file"); safe != "" {
		t.Fatalf("non-http referrer accepted: %q", safe)
	}
	if target := SafeTarget("https://example.org/download?token=secret#credentials"); target != "example.org/download" {
		t.Fatal(target)
	}
	if err := ValidateGoals([]Goal{{Name: "x", Kind: "path", Match: "/?token=x"}}); err == nil {
		t.Fatal("sensitive query goal accepted")
	}
}

func TestKnownUTMSourcesShareReferrerLabels(t *testing.T) {
	for _, test := range []struct{ tag, name, kind string }{
		{"ChatGPT.COM", "ChatGPT", "ai"},
		{"chat.openai.com", "ChatGPT", "ai"},
		{"gemini.google.com", "Gemini", "ai"},
		{"google", "Google", "search"},
		{"ya.ru", "Yandex", "search"},
		{"tg", "Telegram", "messenger"},
		{"l.facebook.com", "Facebook", "social"},
		{"twitter", "X", "social"},
		{"instagram.com", "Instagram", "social"},
		{"youtu.be", "YouTube", "social"},
		{"github", "GitHub", "referral"},
		{"chatgpt.com.example", "chatgpt.com.example", "campaign"},
		{"newsletter", "newsletter", "campaign"},
	} {
		source := SourceAttribution(Campaign{Source: test.tag, Name: "launch"}, "https://unrelated.example/path", "site.example")
		if source != (Attribution{test.name, test.kind, "utm", "launch"}) {
			t.Errorf("utm_source=%q: %+v", test.tag, source)
		}
	}
	if source := SourceAttribution(Campaign{Source: "  "}, "https://t.me/channel", "site.example"); source.Name != "Telegram" || source.Evidence != "referrer" {
		t.Fatalf("empty campaign overwrote referral: %+v", source)
	}
}

func TestExperienceGoalsAllow32WithSeparateFunnelLimit(t *testing.T) {
	goals := make([]Goal, 32)
	for goalIndex := range goals {
		goals[goalIndex] = Goal{Name: fmt.Sprintf("Goal %d", goalIndex), Kind: "page", Page: "/"}
		if goalIndex < 8 {
			goals[goalIndex].Steps = []Goal{{Name: "Viewed", Kind: "page", Page: "/"}}
		}
	}
	goals[0].Primary = true
	if err := ValidateGoals(goals); err != nil {
		t.Fatalf("32 goals including eight funnels must remain valid: %v", err)
	}
	if err := ValidateGoals(append(goals, Goal{Name: "Extra", Kind: "page", Page: "/"})); err == nil {
		t.Fatal("33 goals were accepted")
	}
	goals[8].Steps = []Goal{{Name: "Viewed", Kind: "page", Page: "/"}}
	if err := ValidateGoals(goals); err == nil {
		t.Fatal("nine funnels were accepted")
	}
}

func TestURIGoalsQueryFragmentAndPathCompatibility(t *testing.T) {
	if got := SafeURI("/?b=2&utm_source=github&a=1&token=secret#download"); got != "/?a=1&b=2#download" {
		t.Fatalf("canonical URI = %q", got)
	}
	for _, goal := range []Goal{
		{Name: "fragment", Kind: "uri", Match: "/#download"},
		{Name: "query", Kind: "uri", Match: "/?mode=download"},
		{Name: "legacy", Kind: "path", Match: "/docs/"},
	} {
		if err := ValidateGoals([]Goal{goal}); err != nil {
			t.Fatalf("valid goal rejected: %+v: %v", goal, err)
		}
	}
	if err := ValidateGoals([]Goal{{Name: "private", Kind: "uri", Match: "/?token=secret"}}); err == nil {
		t.Fatal("sensitive query goal accepted")
	}

	now := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	site := New(now)
	site.Goals = []Goal{{Name: "Download section", Kind: "uri", Match: "/#download"}}
	event := experienceEvent("dddddddddddddddd", "tab-a")
	event.URI = "/"
	if !site.Record(event, now, 8<<20) {
		t.Fatal("initial URI view rejected")
	}
	event.Sequence = 2
	event.URI = "/#download"
	if !site.Record(event, now.Add(time.Second), 8<<20) {
		t.Fatal("same-view fragment change rejected")
	}
	report := site.ExperienceReport(now.Add(time.Second), 1, true).View(ExperienceFilter{})
	if report.GoalSessions != 1 {
		t.Fatalf("fragment URI goal not counted: %+v", report.Measures)
	}

	querySite := New(now)
	querySite.Goals = []Goal{{Name: "Query", Kind: "uri", Match: "/?mode=download"}}
	queryEvent := experienceEvent("eeeeeeeeeeeeeeee", "tab-a")
	queryEvent.URI = "/?mode=download"
	if !querySite.Record(queryEvent, now, 8<<20) {
		t.Fatal("query URI view rejected")
	}
	if got := querySite.ExperienceReport(now, 1, true).View(ExperienceFilter{}); got.GoalSessions != 1 {
		t.Fatalf("query URI goal not counted: %+v", got.Measures)
	}
}

func TestExperienceRetentionFiltersAndArchives(t *testing.T) {
	now := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	site := New(now)
	event := experienceEvent("aaaaaaaaaaaaaaaa", "a")
	site.Record(event, now, 8<<20)
	filtered := site.ExperienceReport(now, 1, true).View(ExperienceFilter{Source: "Google"})
	if filtered.Sessions != 0 || len(filtered.Recent) != 0 || filtered.LocalHours[14] != 0 {
		t.Fatal("filter mixed populations")
	}
	site.Prune(now.AddDate(0, 0, 8))
	report := site.ExperienceReport(now.AddDate(0, 0, 8), 30, true)
	if len(report.Recent) != 0 || report.View(ExperienceFilter{}).Views != 1 {
		t.Fatal("detail retention removed aggregates")
	}
	archive := site.ExperienceReport(now.AddDate(0, 0, 8), 30, false)
	if len(archive.Recent) != 0 {
		t.Fatal("archive retains identities")
	}
}
func TestSecuritySignalsRedactionAndBounds(t *testing.T) {
	now := time.Now().UTC()
	state := &SecurityState{}
	for index, pathname := range []string{"/.git/config", "/.env", "/wp-login.php", "/normal.js", "/public.map"} {
		state.Record(RequestObservation{Time: now.Add(time.Duration(index) * time.Second), IP: "192.0.2.1", Path: pathname, Query: "token=secret", Status: 200, Agent: "curl/8"})
	}
	if len(state.Incidents) != 1 || state.Incidents[0].Count != 3 || !state.Incidents[0].PossibleExposure {
		t.Fatalf("incidents: %+v", state.Incidents)
	}
	if ProbeCategory("/article", "q=union+select+password") != "injection" {
		t.Fatal("query signal missed")
	}
	if ProbeCategory("/a/%252e%252e/etc/passwd", "") != "traversal" {
		t.Fatal("encoded traversal missed")
	}
	if ProbeCategory("/_sitebrush/storage", "") != "sitebrush-exploit" {
		t.Fatal("SiteBrush internal route probe missed")
	}
	if ProbeCategory("/sitebrush.db", "") != "sitebrush-exploit" {
		t.Fatal("SiteBrush database probe missed")
	}
	if ProbeCategory("/_sitebrush/analytics", "") != "" || ProbeCategory("/articles/sitebrush", "") != "" {
		t.Fatal("normal SiteBrush route was marked as an attack")
	}
	for _, pathname := range []string{"/_sitebrush/mcp", "/_sitebrush/oauth/authorize", "/_sitebrush/oauth/register", "/_sitebrush/oauth/token", "/_sitebrush/oauth/revoke"} {
		if ProbeCategory(pathname, "") != "" || ProbeCategory(pathname, "q=union+select") != "injection" {
			t.Fatalf("public transport classification lost path/query boundaries: %s", pathname)
		}
		if ProbeCategory(pathname+"/storage", "") != "sitebrush-exploit" {
			t.Fatalf("public transport exception covered a neighbouring path: %s", pathname)
		}
	}
	encoded, _ := json.Marshal(state)
	if strings.Contains(string(encoded), "token=secret") {
		t.Fatal("raw query retained")
	}
	if ClientClass("GPTBot/1") != "ai-crawler" || ClientClass("Mozilla Chrome") != "unknown" {
		t.Fatal("client classification")
	}
	state.Limit(2048)
	state.Prune(now.AddDate(0, 0, 31))
	if len(state.Incidents) != 0 {
		t.Fatal("incident IP survived retention")
	}
	if len(state.Groups) == 0 {
		t.Fatal("daily aggregates removed early")
	}
}

func TestExperienceDetailEvictionKeepsTotals(t *testing.T) {
	// Keep the eviction assertion independent of UTC calendar-day rollover.
	now := time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC)
	site := New(now)
	for index := 0; index < 510; index++ {
		event := experienceEvent(fmt.Sprintf("%016x", index+1), "a")
		event.Visitor = fmt.Sprintf("%016x", index+1000)
		if !site.Record(event, now.Add(time.Duration(index)*time.Millisecond), 64<<20) {
			t.Fatal("observation rejected")
		}
	}
	if len(site.Experience.Recent) != 500 {
		t.Fatalf("detail count %d", len(site.Experience.Recent))
	}
	report := site.ExperienceReport(now.Add(time.Second), 1, true).View(ExperienceFilter{})
	if report.Views != 510 || report.Sessions != 510 {
		t.Fatalf("detail eviction changed totals: %+v", report.Measures)
	}
}

func TestArchiveExcludesSessionAndVisitorIdentities(t *testing.T) {
	now := time.Now().UTC()
	site := New(now)
	event := experienceEvent("aaaaaaaaaaaaaaaa", "a")
	site.Record(event, now, 8<<20)
	report := site.Report(now, 1)
	if len(report.Experience.Recent) == 0 {
		t.Fatal("fixture has no detail")
	}
	encoded, _ := json.Marshal(map[string]Report{dayKey(now): report})
	directory := t.TempDir()
	if err := writeDailyArchive(directory, string(encoded), now); err != nil {
		t.Fatal(err)
	}
	archived, err := os.Open(filepath.Join(directory, "archives", dayKey(now)+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer archived.Close()
	summary, err := DecodeArchive(archived)
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Experience.Recent) != 0 || summary.Views != 1 {
		t.Fatal("archive retained details or lost totals")
	}
	sanitized, _ := json.Marshal(summary)
	if strings.Contains(string(sanitized), event.Visitor) {
		t.Fatal("visitor identity in archive")
	}
}

func TestExperienceLocalHourFallbackAndReturnContext(t *testing.T) {
	now := time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)
	report := ExperienceReport{Recent: []SessionSummary{
		{Started: now, LocalTime: "14:10", Language: "en", Class: "human-likely", Landing: "/", Source: Attribution{Name: "direct-hidden"}},
		{Started: now, LocalTime: "14:45", Language: "en", Class: "human-likely", Landing: "/docs/", Source: Attribution{Name: "GitHub"}},
	}}
	view := report.View(ExperienceFilter{})
	if view.LocalHours[14] != 2 {
		t.Fatalf("local-hour fallback = %v", view.LocalHours)
	}

	site := New(now)
	first := experienceEvent("aaaaaaaaaaaaaaaa", "tab-a")
	first.BrowserContext.Address = "192.0.2.44"
	if !site.Record(first, now, 8<<20) {
		t.Fatal("first session rejected")
	}
	second := experienceEvent("bbbbbbbbbbbbbbbb", "tab-a")
	second.BrowserContext.Address = "192.0.2.44"
	if !site.Record(second, now.Add(time.Hour), 8<<20) {
		t.Fatal("return session rejected")
	}
	detail := site.ExperienceReport(now.Add(time.Hour), 1, true).View(ExperienceFilter{})
	if len(detail.Recent) != 2 || !detail.Recent[0].Returning || detail.Recent[0].ReturnAfterMS <= 0 {
		t.Fatalf("return context missing: %+v", detail.Recent)
	}
	if detail.Recent[0].Address != "192.0.2.44" {
		t.Fatalf("in-memory address lost: %q", detail.Recent[0].Address)
	}
	encoded, err := json.Marshal(detail.Recent[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), "192.0.2.44") {
		t.Fatal("session address was not persisted in bounded detail")
	}

	site.Prune(now.AddDate(0, 0, 8))
	expired := site.ExperienceReport(now.AddDate(0, 0, 8), 30, true)
	if len(expired.Recent) != 0 {
		t.Fatal("session IP detail survived seven-day retention")
	}

	archiveReport := site.Report(now.Add(time.Hour), 1)
	archiveEncoded, err := json.Marshal(map[string]Report{dayKey(now): archiveReport})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	if err := writeDailyArchive(directory, string(archiveEncoded), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	archivedFile, err := os.Open(filepath.Join(directory, "archives", dayKey(now)+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer archivedFile.Close()
	archivedReport, err := DecodeArchive(archivedFile)
	if err != nil {
		t.Fatal(err)
	}
	archivedJSON, err := json.Marshal(archivedReport)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(archivedJSON), "192.0.2.44") {
		t.Fatal("session IP leaked into long-term archive")
	}
}
