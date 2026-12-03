package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestAudienceStoreMigratesAndDeduplicatesAcrossRestart(t *testing.T) {
	root := t.TempDir()
	store := OpenStore(root)
	domain := "audience.example"
	now := time.Now().UTC()
	previous := dayStart(now).Add(-time.Minute)
	event := Event{Version: 2, Visitor: "1111111111111111", View: "2222222222222222", Sequence: 1, Path: "/", Persistent: true, Administrator: true, Signals: []Signal{{Kind: "page"}}}
	event.Session = "session"
	site := New(previous)
	if reason := site.RecordConversion(event, previous, 4<<20); reason != "" {
		t.Fatal(reason)
	}
	state, err := json.Marshal(site)
	if err != nil {
		t.Fatal(err)
	}
	if result := store.Exchange(StorageRequest{Operation: SaveBrowser, Domain: domain, State: string(state), Report: "{}"}); result.Err != nil {
		store.Close()
		t.Fatal(result.Err)
	}
	event.View = "3333333333333333"
	event.Administrator = false
	observation := NewAudienceBatch(event, now)
	result := store.Exchange(StorageRequest{Operation: SaveAudience, Domain: domain, Audience: []AudienceBatch{observation}})
	store.Close()
	if result.Err != nil || len(result.Audience) != 1 || result.Audience[0] != (AudienceReceipt{}) {
		t.Fatalf("first visit: %+v", result)
	}
	store = OpenStore(root)
	t.Cleanup(store.Close)
	result = store.Exchange(StorageRequest{Operation: SaveAudience, Domain: domain, Audience: []AudienceBatch{observation}})
	if result.Err != nil || len(result.Audience) != 1 || !result.Audience[0].Duplicate {
		t.Fatalf("retry after reopen: %+v", result)
	}
	result = store.Exchange(StorageRequest{Operation: ReadBrowserReport, Domain: domain, Days: 7})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	var reports map[string]Report
	if err := json.Unmarshal([]byte(result.Text), &reports); err != nil {
		t.Fatal(err)
	}
	report := reports["7"]
	conversion := report.Conversion
	if conversion.Visitors != 1 || conversion.Audience == nil || len(conversion.Daily) != 2 || conversion.Daily[0].AdministratorVisitors != 1 || conversion.Daily[1].AdministratorVisitors != 0 || len(conversion.PageAudience) != 1 || conversion.PageAudience[0].PageViews != 2 {
		t.Fatalf("history or deduplication changed: %+v", conversion)
	}
	if !report.LastEvent.Equal(now) || report.LastSaved.Before(report.LastEvent) {
		t.Fatalf("timestamps: accepted=%s saved=%s", report.LastEvent, report.LastSaved)
	}
}

func TestAudienceStorageRollsBackBeforeAcknowledgement(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "analytics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	if _, err := database.ExecContext(ctx, `CREATE TABLE checkpoints(kind TEXT PRIMARY KEY,body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if result := saveAudience(ctx, database, nil); result.Err != nil {
		t.Fatal(result.Err)
	}
	if _, err := database.ExecContext(ctx, `CREATE TRIGGER fail_page BEFORE INSERT ON audience_pages BEGIN SELECT RAISE(ABORT, 'write failed'); END`); err != nil {
		t.Fatal(err)
	}
	batch := AudienceBatch{Visitor: "visitor", View: "view", Session: "session", Path: "/", Sequence: 1, At: time.Now().UTC(), Page: true}
	if result := saveAudience(ctx, database, []AudienceBatch{batch}); result.Err == nil || result.Audience != nil {
		t.Fatalf("failed transaction was acknowledged: %+v", result)
	}
	if _, err := database.ExecContext(ctx, `DROP TRIGGER fail_page`); err != nil {
		t.Fatal(err)
	}
	if result := saveAudience(ctx, database, []AudienceBatch{batch}); result.Err != nil || len(result.Audience) != 1 || result.Audience[0] != (AudienceReceipt{}) {
		t.Fatalf("retry after rollback was lost: %+v", result)
	}
}

func TestAudienceReportShowsPartialCoverageBeforeFirstSnapshot(t *testing.T) {
	store := OpenStore(t.TempDir())
	t.Cleanup(store.Close)
	domain := "coverage.example"
	at := time.Now().UTC().Truncate(time.Millisecond)
	batch := AudienceBatch{Visitor: "visitor", View: "view", Session: "session", Path: "/", Sequence: 1, At: at, Page: true}
	if result := store.Exchange(StorageRequest{Operation: SaveAudience, Domain: domain, Audience: []AudienceBatch{batch}}); result.Err != nil {
		t.Fatal(result.Err)
	}
	result := store.Exchange(StorageRequest{Operation: ReadBrowserReport, Domain: domain, Days: 90})
	var reports map[string]Report
	if result.Err != nil || json.Unmarshal([]byte(result.Text), &reports) != nil {
		t.Fatalf("read audience report: %+v", result)
	}
	report := reports["90"]
	if audience := report.Conversion.Audience; audience == nil || !audience.Incomplete || !audience.Since.Equal(at) || audience.Sessions != 1 {
		t.Fatalf("partial audience coverage missing: %+v", audience)
	}
	view := AIReportView(report, domain, "get_site_report", "", true, 1, 0)
	if !view.AudienceIncomplete || !view.Incomplete {
		t.Fatal("AI report lost the coverage warning")
	}
}
