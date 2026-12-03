package analytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"
)

// AudienceBatch is the bounded, privacy-minimized input to the site's SQL owner.
type AudienceBatch struct {
	Visitor, View, Session, Path    string
	Sequence                        int
	At                              time.Time
	Page, Administrator, Persistent bool
}

type AudienceReceipt struct {
	Reason    string
	Duplicate bool
}

func NewAudienceBatch(event Event, at time.Time) AudienceBatch {
	batch := AudienceBatch{Visitor: event.Visitor, View: event.View, Session: event.Session, Path: event.Path, Sequence: event.Sequence, At: at, Administrator: event.Administrator, Persistent: event.Persistent}
	for _, signal := range event.Signals {
		batch.Page = batch.Page || signal.Kind == "page"
	}
	return batch
}

func audienceReady(ctx context.Context, database checkpointWriter) (bool, error) {
	var marker string
	err := database.QueryRowContext(ctx, `SELECT body FROM checkpoints WHERE kind=?`, "browser-audience").Scan(&marker)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// The migration and first observation commit together. Historical conversion
// details and checkpoint format remain usable by the existing snapshot reader.
func initAudience(ctx context.Context, tx *sql.Tx) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS audience_daily (day TEXT PRIMARY KEY, visitors INTEGER, administrators INTEGER)`,
		`CREATE TABLE IF NOT EXISTS audience_days (day TEXT, visitor TEXT, administrator INTEGER, persistent INTEGER, PRIMARY KEY(day,visitor))`,
		`CREATE TABLE IF NOT EXISTS audience_visits (visitor TEXT, session TEXT, first_at BIGINT, last_at BIGINT, returned INTEGER, PRIMARY KEY(visitor,session,first_at))`,
		`CREATE TABLE IF NOT EXISTS audience_pages (day TEXT, visitor TEXT, session TEXT, first_at BIGINT, path TEXT, views INTEGER, PRIMARY KEY(day,visitor,session,first_at,path))`,
		`CREATE TABLE IF NOT EXISTS audience_deliveries (visitor TEXT, view_id TEXT, path TEXT, sequence INTEGER, seen BIGINT, viewed INTEGER, PRIMARY KEY(visitor,view_id))`,
		`CREATE INDEX IF NOT EXISTS audience_visits_last ON audience_visits(last_at)`,
		`CREATE INDEX IF NOT EXISTS audience_deliveries_seen ON audience_deliveries(seen)`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT body FROM checkpoints WHERE kind=?`, "browser-state").Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var old Site
	// A broken optional snapshot must not indefinitely prevent new visits.
	if json.Unmarshal([]byte(raw), &old) == nil && old.Conversion != nil {
		if err := importAudience(ctx, tx, old.Conversion, time.Now().UTC()); err != nil {
			return err
		}
		if since := old.Conversion.AudienceSince; !since.IsZero() {
			if err := writeCheckpoint(ctx, tx, "browser-audience-since", since.Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
	}
	return writeCheckpoint(ctx, tx, "browser-audience", "1")
}

func importAudience(ctx context.Context, tx *sql.Tx, history *ConversionState, now time.Time) error {
	cutoff := dayKey(now.AddDate(0, 0, 1-RetentionDays))
	for identity, visitor := range history.Visitors {
		if visitor == nil {
			continue
		}
		for day := range visitor.Days {
			if day >= cutoff {
				if _, err := tx.ExecContext(ctx, `INSERT INTO audience_days VALUES(?,?,?,?)`, day, identity, visitor.AdministratorDays[day], visitor.Persistent); err != nil {
					return err
				}
			}
		}
		for _, visit := range visitor.Visits {
			if visit == nil || dayKey(visit.Last) < cutoff {
				continue
			}
			first, last := visit.First.UnixMilli(), visit.Last.UnixMilli()
			if _, err := tx.ExecContext(ctx, `INSERT INTO audience_visits VALUES(?,?,?,?,?)`, identity, visit.Session, first, last, visit.First.After(visitor.FirstVisit)); err != nil {
				return err
			}
			for key := range visit.Pages {
				if len(key) > 11 && key[:10] >= cutoff {
					if err := addAudiencePage(ctx, tx, key[:10], identity, visit.Session, first, key[11:], 0); err != nil {
						return err
					}
				}
			}
		}
		// Checkpoints retained page totals per day and exact session membership
		// separately, so imported view totals have no invented session identity.
		for _, observation := range visitor.Behaviour {
			if observation != nil && observation.Kind == "page" && observation.Date >= cutoff {
				if err := addAudiencePage(ctx, tx, observation.Date, identity, "", 0, observation.Page, observation.Count); err != nil {
					return err
				}
			}
		}
		for view, delivery := range visitor.Deliveries {
			if delivery != nil && now.Sub(delivery.Seen) <= 24*time.Hour {
				if _, err := tx.ExecContext(ctx, `INSERT INTO audience_deliveries VALUES(?,?,?,?,?,?)`, identity, view, delivery.Path, delivery.Sequence, delivery.Seen.UnixMilli(), true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func addAudiencePage(ctx context.Context, tx *sql.Tx, day, visitor, session string, first int64, path string, views int) error {
	updated, err := tx.ExecContext(ctx, `UPDATE audience_pages SET views=views+? WHERE day=? AND visitor=? AND session=? AND first_at=? AND path=?`, views, day, visitor, session, first, path)
	if err != nil {
		return err
	}
	count, err := updated.RowsAffected()
	if err != nil || count > 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audience_pages VALUES(?,?,?,?,?,?)`, day, visitor, session, first, path, views)
	return err
}

func recordAudienceBatch(ctx context.Context, tx *sql.Tx, batch AudienceBatch) (AudienceReceipt, error) {
	at := batch.At.UnixMilli()
	day := dayKey(batch.At)
	var sequence int
	var path string
	var viewed bool
	err := tx.QueryRowContext(ctx, `SELECT sequence,path,viewed FROM audience_deliveries WHERE visitor=? AND view_id=?`, batch.Visitor, batch.View).Scan(&sequence, &path, &viewed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AudienceReceipt{}, err
	}
	if sequence > 0 && path != batch.Path {
		return AudienceReceipt{Reason: "view_sequence"}, nil
	}
	if sequence >= batch.Sequence {
		return AudienceReceipt{Duplicate: true}, nil
	}
	if sequence == 0 && batch.Sequence != 1 && !batch.Page {
		return AudienceReceipt{Reason: "view_sequence"}, nil
	}
	page := batch.Page && !viewed
	if sequence == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO audience_deliveries VALUES(?,?,?,?,?,?)`, batch.Visitor, batch.View, batch.Path, batch.Sequence, at, batch.Page)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE audience_deliveries SET sequence=?,seen=?,viewed=? WHERE visitor=? AND view_id=?`, batch.Sequence, at, viewed || batch.Page, batch.Visitor, batch.View)
	}
	if err != nil || !page && !viewed {
		return AudienceReceipt{}, err
	}
	var existing bool
	err = tx.QueryRowContext(ctx, `SELECT administrator FROM audience_days WHERE day=? AND visitor=?`, day, batch.Visitor).Scan(&existing)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO audience_days VALUES(?,?,?,?)`, day, batch.Visitor, batch.Administrator, batch.Persistent)
	case err == nil && batch.Administrator && !existing:
		_, err = tx.ExecContext(ctx, `UPDATE audience_days SET administrator=? WHERE day=? AND visitor=?`, true, day, batch.Visitor)
	}
	if err != nil {
		return AudienceReceipt{}, err
	}
	var first, last int64
	err = tx.QueryRowContext(ctx, `SELECT first_at,last_at FROM audience_visits WHERE visitor=? AND session=? ORDER BY first_at DESC LIMIT 1`, batch.Visitor, batch.Session).Scan(&first, &last)
	if errors.Is(err, sql.ErrNoRows) || err == nil && at-last > (30*time.Minute).Milliseconds() {
		first = at
		var prior int64
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM audience_visits WHERE visitor=?`, batch.Visitor).Scan(&prior)
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO audience_visits VALUES(?,?,?,?,?)`, batch.Visitor, batch.Session, first, at, prior > 0)
		}
	} else if err == nil && at > last {
		_, err = tx.ExecContext(ctx, `UPDATE audience_visits SET last_at=? WHERE visitor=? AND session=? AND first_at=?`, at, batch.Visitor, batch.Session, first)
	}
	if err == nil && page {
		err = addAudiencePage(ctx, tx, day, batch.Visitor, batch.Session, first, batch.Path, 1)
	}
	return AudienceReceipt{}, err
}

func saveAudience(ctx context.Context, database *sql.DB, batches []AudienceBatch) StorageResult {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return StorageResult{Err: err}
	}
	defer tx.Rollback()
	ready, err := audienceReady(ctx, tx)
	if err == nil && !ready {
		err = initAudience(ctx, tx)
	}
	if err != nil {
		return StorageResult{Err: err}
	}
	now := time.Now().UTC()
	var lastDay string
	err = tx.QueryRowContext(ctx, `SELECT body FROM checkpoints WHERE kind=?`, "browser-audience-pruned").Scan(&lastDay)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return StorageResult{Err: err}
	}
	if lastDay != dayKey(now) {
		cutoff := dayStart(now).AddDate(0, 0, 1-RetentionDays)
		if _, err := tx.ExecContext(ctx, `INSERT INTO audience_daily SELECT day, COUNT(*), SUM(administrator) FROM audience_days WHERE day<? GROUP BY day`, dayKey(cutoff)); err != nil {
			return StorageResult{Err: err}
		}
		for _, expiry := range []struct {
			query  string
			before any
		}{
			{`DELETE FROM audience_daily WHERE day<?`, dayKey(now.AddDate(0, -13, 0))},
			{`DELETE FROM audience_days WHERE day<?`, dayKey(cutoff)},
			{`DELETE FROM audience_pages WHERE day<?`, dayKey(cutoff)},
			{`DELETE FROM audience_visits WHERE last_at<?`, cutoff.UnixMilli()},
			{`DELETE FROM audience_deliveries WHERE seen<?`, now.Add(-24 * time.Hour).UnixMilli()},
		} {
			if _, err := tx.ExecContext(ctx, expiry.query, expiry.before); err != nil {
				return StorageResult{Err: err}
			}
		}
		if err := writeCheckpoint(ctx, tx, "browser-audience-pruned", dayKey(now)); err != nil {
			return StorageResult{Err: err}
		}
	}
	var lastEvent time.Time
	receipts := make([]AudienceReceipt, len(batches))
	for index, batch := range batches {
		receipt, err := recordAudienceBatch(ctx, tx, batch)
		if err != nil {
			return StorageResult{Err: err}
		}
		receipts[index] = receipt
		if receipt.Reason == "" && !receipt.Duplicate && batch.At.After(lastEvent) {
			lastEvent = batch.At
		}
	}
	if !lastEvent.IsZero() {
		since, hasCoverage, err := audienceSince(ctx, tx)
		if err != nil {
			return StorageResult{Err: err}
		}
		if !hasCoverage && !since.IsZero() {
			if err := writeCheckpoint(ctx, tx, "browser-audience-since", since.Format(time.RFC3339Nano)); err != nil {
				return StorageResult{Err: err}
			}
		}
		var prior string
		err = tx.QueryRowContext(ctx, `SELECT body FROM checkpoints WHERE kind=?`, "browser-audience-event").Scan(&prior)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return StorageResult{Err: err}
		}
		previous, _ := time.Parse(time.RFC3339Nano, prior)
		if lastEvent.After(previous) {
			if err := writeCheckpoint(ctx, tx, "browser-audience-event", lastEvent.Format(time.RFC3339Nano)); err != nil {
				return StorageResult{Err: err}
			}
		}
		if err := writeCheckpoint(ctx, tx, "browser-audience-saved", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return StorageResult{Err: err}
		}
	}
	if err := tx.Commit(); err != nil {
		return StorageResult{Err: err}
	}
	return StorageResult{Audience: receipts}
}

func reportWithAudience(ctx context.Context, database *sql.DB, reportsJSON string, selectedDays int) (string, error) {
	ready, err := audienceReady(ctx, database)
	if err != nil || !ready {
		return reportsJSON, err
	}
	reports := map[string]Report{}
	if reportsJSON != "" {
		if err := json.Unmarshal([]byte(reportsJSON), &reports); err != nil {
			return "", err
		}
	}
	for _, days := range []int{1, 7, 30, 90} {
		if selectedDays != 0 && selectedDays != days {
			continue
		}
		key := strconv.Itoa(days)
		report := reports[key]
		if err := applyAudienceReport(ctx, database, &report, time.Now().UTC(), days); err != nil {
			return "", err
		}
		reports[key] = report
	}
	encoded, err := json.Marshal(reports)
	return string(encoded), err
}

func archiveWithAudience(ctx context.Context, database *sql.DB, archive string) (string, error) {
	ready, err := audienceReady(ctx, database)
	if err != nil || !ready {
		return archive, err
	}
	reports := map[string]Report{}
	if err := json.Unmarshal([]byte(archive), &reports); err != nil {
		return "", err
	}
	for day, report := range reports {
		end, err := time.Parse(time.DateOnly, day)
		if err != nil {
			return "", err
		}
		end = end.AddDate(0, 0, 1).Add(-time.Nanosecond)
		if err := applyAudienceReport(ctx, database, &report, end, 1); err != nil {
			return "", err
		}
		reports[day] = report
	}
	encoded, err := json.Marshal(reports)
	return string(encoded), err
}

func audienceSince(ctx context.Context, database checkpointWriter) (time.Time, bool, error) {
	var stored string
	err := database.QueryRowContext(ctx, `SELECT body FROM checkpoints WHERE kind=?`, "browser-audience-since").Scan(&stored)
	if err == nil {
		since, parseErr := time.Parse(time.RFC3339Nano, stored)
		return since, true, parseErr
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, err
	}
	// Databases first written by an older collector may have observations
	// but no coverage marker. The first session is the earliest known start.
	var first sql.NullInt64
	if err := database.QueryRowContext(ctx, `SELECT MIN(first_at) FROM audience_visits`).Scan(&first); err != nil || !first.Valid {
		return time.Time{}, false, err
	}
	return time.UnixMilli(first.Int64).UTC(), false, nil
}

func applyAudienceReport(ctx context.Context, database *sql.DB, report *Report, now time.Time, days int) error {
	start := dayStart(now).AddDate(0, 0, 1-days)
	from, through := dayKey(start), dayKey(now)
	conversion := &report.Conversion
	conversion.Version = 2
	for _, checkpoint := range []struct {
		kind  string
		stamp *time.Time
	}{
		{"browser-audience-event", &report.LastEvent}, {"browser-audience-saved", &report.LastSaved},
	} {
		var stored string
		err := database.QueryRowContext(ctx, `SELECT body FROM checkpoints WHERE kind=?`, checkpoint.kind).Scan(&stored)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if stamp, err := time.Parse(time.RFC3339Nano, stored); err == nil && stamp.After(*checkpoint.stamp) {
			*checkpoint.stamp = stamp
		}
	}
	report.Generated, report.Days, report.PeriodStart, report.PeriodEnd = now, days, start, now
	since, _, err := audienceSince(ctx, database)
	if err != nil {
		return err
	}
	incomplete := conversion.Incomplete
	if conversion.Audience != nil {
		incomplete = incomplete || conversion.Audience.Incomplete
		if since.IsZero() {
			since = conversion.Audience.Since
		}
	}
	conversion.Audience = &AudienceMetrics{
		Since:      since,
		Incomplete: incomplete || since.IsZero() || since.After(start),
	}
	if err := database.QueryRowContext(ctx, `SELECT COUNT(DISTINCT visitor), COUNT(DISTINCT CASE WHEN persistent=0 THEN visitor END) FROM audience_days WHERE day BETWEEN ? AND ?`, from, through).Scan(&conversion.Visitors, &conversion.Temporary); err != nil {
		return err
	}
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT CASE WHEN returned=1 THEN visitor END) FROM audience_visits WHERE last_at>=? AND first_at<=?`, start.UnixMilli(), now.UnixMilli()).Scan(&conversion.Audience.Sessions, &conversion.Audience.ReturningUsers); err != nil {
		return err
	}
	rows, err := database.QueryContext(ctx, `SELECT day,visitors,administrators FROM audience_daily WHERE day<=? UNION ALL SELECT day,COUNT(*),SUM(administrator) FROM audience_days WHERE day<=? GROUP BY day`, through, through)
	if err != nil {
		return err
	}
	for rows.Next() {
		var daily ConversionDay
		if err := rows.Scan(&daily.Date, &daily.Visitors, &daily.AdministratorVisitors); err != nil {
			rows.Close()
			return err
		}
		conversion.Daily = replaceAudienceDay(conversion.Daily, daily)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	sort.Slice(conversion.Daily, func(i, j int) bool { return conversion.Daily[i].Date < conversion.Daily[j].Date })
	if err := database.QueryRowContext(ctx, `SELECT COALESCE(SUM(views),0) FROM audience_pages WHERE day BETWEEN ? AND ?`, from, through).Scan(&report.Views); err != nil {
		return err
	}
	return reportAudiencePages(ctx, database, conversion, from, through)
}

func replaceAudienceDay(days []ConversionDay, day ConversionDay) []ConversionDay {
	for index, existing := range days {
		if existing.Date == day.Date {
			days[index] = day
			return days
		}
	}
	return append(days, day)
}

func reportAudiencePages(ctx context.Context, database *sql.DB, conversion *ConversionReport, from, through string) error {
	rows, err := database.QueryContext(ctx, `SELECT path, SUM(views),COUNT(*),SUM(CASE WHEN days>1 THEN 1 ELSE 0 END),SUM(sessions),SUM(CASE WHEN sessions>1 THEN 1 ELSE 0 END),SUM(same_day) FROM (
		SELECT path,visitor, SUM(views) AS views,COUNT(DISTINCT day) AS days,COUNT(DISTINCT CASE WHEN first_at<>0 THEN first_at END) AS sessions,MAX(same_day) AS same_day FROM (
			SELECT path,visitor,day,first_at,views,CASE WHEN COUNT(CASE WHEN first_at<>0 THEN 1 END) OVER (PARTITION BY path,visitor,day)>1 THEN 1 ELSE 0 END AS same_day
			FROM audience_pages WHERE day BETWEEN ? AND ?
		) AS daily GROUP BY path,visitor
	) AS per_visitor GROUP BY path ORDER BY SUM(views) DESC,path LIMIT 512`, from, through)
	if err != nil {
		return err
	}
	defer rows.Close()
	conversion.PageAudience = []PageAudience{}
	for rows.Next() {
		page := PageAudience{Sessions: new(int), ReturningUsers: new(int), ReturningSameDay: new(int)}
		if err := rows.Scan(&page.Page, &page.PageViews, &page.Users, &page.ReturningOnOtherDays, page.Sessions, page.ReturningUsers, page.ReturningSameDay); err != nil {
			return err
		}
		conversion.PageAudience = append(conversion.PageAudience, page)
	}
	return rows.Err()
}
