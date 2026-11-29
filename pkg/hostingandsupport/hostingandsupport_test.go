package hostingandsupport

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/matveynator/sitebrush/v2/pkg/expenses"
	"github.com/matveynator/sitebrush/v2/pkg/mailmonitor"
	"github.com/matveynator/sitebrush/v2/pkg/migrations"
	_ "modernc.org/sqlite"
)

func TestMailEventFilterMigrationRestoresExistingHistory(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mail-history.db"))
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	t.Cleanup(func() { database.Close() })
	boundary := context.Background()
	if err := Migrate(boundary, database); err != nil {
		t.Fatal(err)
	}
	store := mailmonitor.Store{DB: database}
	for _, stage := range []string{"recovery_requested", "recovery_complete"} {
		if err := store.Append(boundary, mailmonitor.Event{ID: stage, InstallationID: "desktop", FlowID: "flow", Kind: "recovery", Stage: stage}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.Exec(`DROP TABLE mail_journal_stages`); err != nil {
		t.Fatal(err)
	}
	// Emulate the previous append-only ledger, which already rebuilt the journal.
	previousStepCount := len(hostingSchemaSteps(boundary, false)) - 2
	if _, err := database.Exec(`DELETE FROM application_migration_steps WHERE component='billing-schema-v27' AND ordinal>?`, previousStepCount); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(boundary, database); err != nil {
		t.Fatal("existing journal cannot upgrade", err)
	}
	operations, count, err := store.Journal(boundary, mailmonitor.Filter{InstallationID: "desktop", Stage: "recovery_requested"})
	if err != nil || count != 1 || len(operations) != 1 || operations[0].Stage != "recovery_complete" {
		t.Fatalf("upgrade did not restore historical filtering: %+v count=%d error=%v", operations, count, err)
	}
}

func TestServerExpensePolicyRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "expenses.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	saved, err := store.SaveServerExpensePolicy(context.Background(), expenses.ServerPolicy{
		InstallationID:            "local",
		Mode:                      expenses.ModeActual,
		DiskRatePer100GBMinor:     1500,
		ActualMonthlyExpenseMinor: 7500,
		Currency:                  "eur",
		FreeSiteThresholdBytes:    100 * expenses.DecimalMegabyte,
		BillingCapacityPercent:    45,
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, found := store.ServerExpensePolicy(context.Background(), "local", 500*expenses.DecimalGigabyte)
	if !found || loaded.Mode != expenses.ModeActual || loaded.ActualMonthlyExpenseMinor != 7500 || loaded.DiskRatePer100GBMinor != 1500 || loaded.FreeSiteThresholdBytes != 100*expenses.DecimalMegabyte || loaded.BillingCapacityPercent != 45 || loaded.Currency != "EUR" || loaded.EffectiveAt != saved.EffectiveAt {
		t.Fatalf("loaded policy = %#v", loaded)
	}
}

func TestBuildSitesMarksOnlyServerMainDomain(t *testing.T) {
	sites := BuildSitesWithDemoAndMainDomain([]SiteUsage{
		{
			Domain:     "example.com",
			LimitBytes: DefaultStorageLimitBytes,
		},
		{
			Domain:     "client.example.com",
			Aliases:    []string{"client.com"},
			LimitBytes: DefaultStorageLimitBytes,
		},
	}, nil, nil, "example.com", "", "example.com")

	if len(sites) != 2 {
		t.Fatalf("sites = %d, want 2", len(sites))
	}
	sitesByDomain := make(map[string]Site, len(sites))
	for _, site := range sites {
		sitesByDomain[site.Domain] = site
	}
	mainSite := sitesByDomain["example.com"]
	clientSite := sitesByDomain["client.example.com"]
	if !mainSite.IsMainDomain {
		t.Fatalf("main domain site was not marked: %#v", mainSite)
	}
	if clientSite.IsMainDomain {
		t.Fatalf("client subdomain with second-level alias was marked as main: %#v", clientSite)
	}
	if clientSite.Aliases != "client.com" {
		t.Fatalf("client aliases = %q, want client.com", clientSite.Aliases)
	}
}

func TestBuildSitesIncludesAssignedPlanQuotaLabels(t *testing.T) {
	plans := []Plan{{
		ID:         7,
		Name:       "Pro",
		QuotaBytes: 20 * 1024 * 1024 * 1024,
		QuotaLabel: "20 GB",
	}}
	assignments := map[string]ServiceAssignment{
		"paid.example.com": {PlanID: 7, ServiceStatus: "paid"},
	}
	sites := BuildSitesWithDemoAndMainDomain([]SiteUsage{
		{
			Domain:     "paid.example.com",
			UsedBytes:  5 * 1024 * 1024 * 1024,
			LimitBytes: 30 * 1024 * 1024 * 1024,
		},
		{
			Domain:     "free.example.com",
			UsedBytes:  1024,
			LimitBytes: DefaultStorageLimitBytes,
		},
	}, plans, assignments, "paid.example.com", "", "")

	sitesByDomain := make(map[string]Site, len(sites))
	for _, site := range sites {
		sitesByDomain[site.Domain] = site
	}
	paidSite := sitesByDomain["paid.example.com"]
	if paidSite.PlanName != "Pro" || paidSite.PlanQuotaLabel != "20 GB" {
		t.Fatalf("paid site plan = %q %q, want Pro 20 GB", paidSite.PlanName, paidSite.PlanQuotaLabel)
	}
	if paidSite.QuotaInput != "30gb" || paidSite.LimitLabel != "30.0 GB" {
		t.Fatalf("paid site quota = input:%q label:%q, want actual 30 GB limit", paidSite.QuotaInput, paidSite.LimitLabel)
	}
	freeSite := sitesByDomain["free.example.com"]
	if freeSite.PlanName != "" || freeSite.PlanQuotaLabel != "" {
		t.Fatalf("free site plan = %q %q, want empty labels", freeSite.PlanName, freeSite.PlanQuotaLabel)
	}
}

func TestBillingPriceForUsedBytesChargesOnlyUsageAboveFreeLimit(t *testing.T) {
	const megabyte = int64(1000 * 1000)
	tests := []struct {
		name              string
		usedBytes         int64
		wantUsedMegabytes int64
		wantBillableMB    int64
		wantAmount        string
		wantBillable      bool
		wantStatus        string
	}{
		{
			name:              "empty site is free with zero price",
			usedBytes:         0,
			wantUsedMegabytes: 0,
			wantBillableMB:    0,
			wantAmount:        "0.00",
			wantBillable:      false,
			wantStatus:        "бесплатно до 1 GiB",
		},
		{
			name:              "included five hundred megabytes is displayed but free",
			usedBytes:         500 * megabyte,
			wantUsedMegabytes: 500,
			wantBillableMB:    0,
			wantAmount:        "0.00",
			wantBillable:      false,
			wantStatus:        "бесплатно до 1 GiB",
		},
		{
			name:              "one gibibyte remains free",
			usedBytes:         BillingFreeBytes,
			wantUsedMegabytes: 1074,
			wantBillableMB:    0,
			wantAmount:        "0.00",
			wantBillable:      false,
			wantStatus:        "бесплатно до 1 GiB",
		},
		{
			name:              "one megabyte beyond the free allowance is billable",
			usedBytes:         BillingFreeBytes + megabyte,
			wantUsedMegabytes: 1075,
			wantBillableMB:    1,
			wantAmount:        "0.01",
			wantBillable:      true,
			wantStatus:        "к выставлению",
		},
		{
			name:              "one billable gigabyte costs two euros",
			usedBytes:         BillingFreeBytes + 1000*megabyte,
			wantUsedMegabytes: 2074,
			wantBillableMB:    1000,
			wantAmount:        "2.00",
			wantBillable:      true,
			wantStatus:        "к выставлению",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			price := BillingPriceForUsedBytes(test.usedBytes)
			if price.UsedMegabytes != test.wantUsedMegabytes {
				t.Fatalf("UsedMegabytes = %d, want %d", price.UsedMegabytes, test.wantUsedMegabytes)
			}
			if price.BillableMegabytes != test.wantBillableMB {
				t.Fatalf("BillableMegabytes = %d, want %d", price.BillableMegabytes, test.wantBillableMB)
			}
			if price.Amount != test.wantAmount {
				t.Fatalf("Amount = %q, want %q", price.Amount, test.wantAmount)
			}
			if price.Billable != test.wantBillable {
				t.Fatalf("Billable = %v, want %v", price.Billable, test.wantBillable)
			}
			if price.StatusText != test.wantStatus {
				t.Fatalf("StatusText = %q, want %q", price.StatusText, test.wantStatus)
			}
			if price.Currency != "EUR" {
				t.Fatalf("Currency = %q, want EUR", price.Currency)
			}
		})
	}
}

func TestBillableSiteCountUsesBillingThreshold(t *testing.T) {
	sites := []ServerSiteView{
		{Domain: "free.example.com", BillingBillable: false},
		{Domain: "paid.example.com", BillingBillable: true},
		{Domain: "", BillingBillable: true},
	}
	if count := BillableSiteCount(sites); count != 1 {
		t.Fatalf("BillableSiteCount = %d, want 1", count)
	}
}

func TestServiceMailInstallationsDoesNotBlockSingleConnectionDatabase(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	if err := store.UpsertServiceMailInstallation(context.Background(), "installation-1", "public-key", "203.0.113.10", "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := store.LogServiceMailEvent(context.Background(), ServiceMailEvent{InstallationID: "installation-1", SourceIP: "203.0.113.10", Recipient: "admin@example.net", RecipientDomain: "example.net", CodeKind: "login_code", Status: "sent"}); err != nil {
		t.Fatal(err)
	}

	done := make(chan []ServiceMailInstallation, 1)
	go func() {
		done <- store.ServiceMailInstallations(context.Background())
	}()
	select {
	case installations := <-done:
		if len(installations) != 1 {
			t.Fatalf("installations = %d, want 1", len(installations))
		}
		if installations[0].SentCount != 1 {
			t.Fatalf("sent count = %d, want 1", installations[0].SentCount)
		}
	case <-time.After(time.Second):
		t.Fatal("ServiceMailInstallations blocked with a single open database connection")
	}
}

func TestServiceMailSettingsRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	if !store.ServiceMailRelayEnabled(context.Background()) {
		t.Fatal("service mail relay should be enabled by default")
	}
	if err := store.SaveServiceMailSettings(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if store.ServiceMailRelayEnabled(context.Background()) {
		t.Fatal("service mail relay setting did not save disabled state")
	}
}

func TestPanelSnapshotRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	want := PanelSnapshotRecord{Version: 1, PayloadJSON: `{"main_domain":"sitebrush.com"}`, BuiltAt: "2026-07-22T12:00:00Z"}
	if err := store.SavePanelSnapshot(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	got, found := store.PanelSnapshot(context.Background())
	if !found || got != want {
		t.Fatalf("snapshot = %#v found=%v, want %#v", got, found, want)
	}
	want.PayloadJSON = `{"main_domain":"example.com"}`
	if err := store.SavePanelSnapshot(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	got, found = store.PanelSnapshot(context.Background())
	if !found || got != want {
		t.Fatalf("updated snapshot = %#v found=%v, want %#v", got, found, want)
	}
}

func TestDeleteServiceMailEventsDeletesOnlySelectedRows(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	for _, event := range []ServiceMailEvent{
		{InstallationID: "installation-1", SourceIP: "203.0.113.10", Recipient: "one@example.net", RecipientDomain: "example.net", CodeKind: "login_code", Status: "sent"},
		{InstallationID: "installation-1", SourceIP: "203.0.113.10", Recipient: "two@example.net", RecipientDomain: "example.net", CodeKind: "login_code", Status: "error"},
		{InstallationID: "installation-2", SourceIP: "203.0.113.11", Recipient: "three@example.net", RecipientDomain: "example.net", CodeKind: "email_confirm", Status: "sent"},
	} {
		if err := store.LogServiceMailEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	events := store.ServiceMailEvents(context.Background(), 10)
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}
	if err := store.DeleteServiceMailEvents(context.Background(), []int{events[0].ID, events[2].ID, 0, -1}); err != nil {
		t.Fatal(err)
	}
	events = store.ServiceMailEvents(context.Background(), 10)
	if len(events) != 1 {
		t.Fatalf("events after delete = %d, want 1: %#v", len(events), events)
	}
	if events[0].Recipient != "two@example.net" {
		t.Fatalf("remaining recipient = %q, want two@example.net", events[0].Recipient)
	}
	if err := store.DeleteServiceMailEvents(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	events = store.ServiceMailEvents(context.Background(), 10)
	if len(events) != 1 {
		t.Fatalf("events after empty delete = %d, want 1", len(events))
	}
}

func TestSupportEventsRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	event := HostingSnapshotEvent{
		Kind:    "client_login",
		Status:  "success",
		Email:   "Owner@Example.COM ",
		Domain:  "Host.Example.COM ",
		Message: "client signed in",
	}
	if err := store.LogSupportEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	events := store.SupportEvents(context.Background(), 10)
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].Kind != "client_login" || events[0].Status != "success" {
		t.Fatalf("event status was not preserved: %#v", events[0])
	}
	if events[0].Email != "owner@example.com" || events[0].Domain != "host.example.com" {
		t.Fatalf("event identity was not normalized: %#v", events[0])
	}
	if events[0].Message != "client signed in" || events[0].CreatedAt == "" {
		t.Fatalf("event details missing: %#v", events[0])
	}
}

func TestPaymentProvidersAndInvoicesRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	providers := store.PaymentProviders(context.Background())
	if len(providers) != 4 {
		t.Fatalf("providers = %d, want 4", len(providers))
	}
	if providers[0].Provider != "sitebrush_com" || !providers[0].Enabled || providers[1].Provider != "stripe" || providers[2].Provider != "paypal" || providers[3].Provider != "sbp" {
		t.Fatalf("providers order = %#v", providers)
	}
	demoInvoice, err := store.CreateInvoice(context.Background(), Invoice{
		CustomerEmail: "demo@example.com",
		Domain:        "demo.example.com",
		Amount:        "1000",
		Currency:      "RUB",
	})
	if err != nil {
		t.Fatal(err)
	}
	if demoInvoice.Provider != "sitebrush_com" || !strings.Contains(demoInvoice.PaymentURL, "hosting_and_support_demo_payment") {
		t.Fatalf("demo invoice did not use SiteBrush.com payment defaults: %#v", demoInvoice)
	}
	if _, err := store.CreateInvoice(context.Background(), Invoice{
		CustomerEmail: "client@example.com",
		Domain:        "example.com",
		Amount:        "1500",
		Currency:      "RUB",
		Provider:      "stripe",
	}); err == nil {
		t.Fatal("CreateInvoice with disabled provider succeeded")
	}
	stripeTemplate := "https://pay.example.test/{invoice}?amount={amount}&currency={currency}&email={email}&domain={domain}"
	if err := store.SavePaymentProvider(context.Background(), PaymentProvider{
		Provider:     "stripe",
		Enabled:      true,
		PaymentURL:   stripeTemplate,
		Instructions: "Stripe Checkout link",
	}); err != nil {
		t.Fatal(err)
	}
	createdInvoice, err := store.CreateInvoice(context.Background(), Invoice{
		CustomerEmail:   "Client+Billing@Example.COM ",
		Domain:          "Example.COM ",
		PlanName:        "Pro",
		Amount:          "1500.50",
		Currency:        "rub",
		Provider:        "stripe",
		DueAt:           "2026-07-01",
		Notes:           "hosting",
		Recurring:       true,
		RecurringPeriod: "quarterly",
	})
	if err != nil {
		t.Fatal(err)
	}
	if createdInvoice.ID == 0 || createdInvoice.Number == "" || createdInvoice.Status != "issued" {
		t.Fatalf("created invoice missing identity or status: %#v", createdInvoice)
	}
	if createdInvoice.CustomerEmail != "client+billing@example.com" || createdInvoice.Domain != "example.com" || createdInvoice.Currency != "RUB" {
		t.Fatalf("created invoice was not normalized: %#v", createdInvoice)
	}
	if !createdInvoice.Recurring || createdInvoice.RecurringPeriod != "quarterly" {
		t.Fatalf("created invoice recurring settings were not saved: %#v", createdInvoice)
	}
	for _, expectedPart := range []string{"amount=1500.50", "currency=RUB", "email=client%2Bbilling%40example.com", "domain=example.com"} {
		if !strings.Contains(createdInvoice.PaymentURL, expectedPart) {
			t.Fatalf("payment URL %q does not contain %q", createdInvoice.PaymentURL, expectedPart)
		}
	}
	invoices := store.Invoices(context.Background(), 10)
	if len(invoices) != 2 {
		t.Fatalf("invoices = %d, want 2", len(invoices))
	}
	if !invoices[0].Recurring || invoices[0].RecurringPeriod != "quarterly" {
		t.Fatalf("stored invoice recurring settings were not loaded: %#v", invoices[0])
	}
	paidInvoice, err := store.UpdateInvoiceStatus(context.Background(), createdInvoice.ID, "paid")
	if err != nil {
		t.Fatal(err)
	}
	if paidInvoice.Status != "paid" || paidInvoice.PaidAt == "" {
		t.Fatalf("paid invoice status was not saved: %#v", paidInvoice)
	}
}

func TestHostingSnapshotRegistryRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	now := time.Now().UTC().Format(time.RFC3339)
	snapshot := HostingSnapshot{
		Version:              1,
		InstallationID:       "installation-1",
		OwnerEmail:           "owner@example.com",
		ServerIP:             "203.0.113.10",
		ServerStatus:         "IP 203.0.113.10",
		ServerDomain:         "host.example.com",
		SitebrushVersion:     "v1",
		OSName:               "linux",
		OSVersion:            "Debian",
		CPUModel:             "amd64",
		CPUCores:             4,
		CPUUsagePercent:      42.5,
		LoadAverage:          1.25,
		TopCPUProcessName:    "sitebrush",
		TopCPUProcessPID:     1234,
		TopCPUProcessPercent: 88.4,
		RAMTotalBytes:        8 * 1024 * 1024 * 1024,
		DiskFreeBytes:        20 * 1024 * 1024 * 1024,
		DiskTotalBytes:       40 * 1024 * 1024 * 1024,
		Plans: []HostingSnapshotPlan{{
			Name:          "Pro",
			QuotaBytes:    10 * 1024 * 1024 * 1024,
			SiteLimit:     3,
			Price:         "10",
			Currency:      "USD",
			BillingPeriod: "monthly",
			PaidStatus:    "paid",
			IsDefault:     true,
		}},
		Roles: []HostingSnapshotRole{
			{Email: "owner@example.com", Role: "superadmin", Scope: "installation"},
			{Email: "site@example.com", Role: "site_admin", Scope: "site", Domain: "client.example.com"},
		},
		Sites: []HostingSnapshotSite{{
			Domain:         "client.example.com",
			OwnerEmail:     "site@example.com",
			UsedBytes:      12,
			LimitBytes:     10,
			PlanName:       "Pro",
			PlanStatus:     "active",
			PlanPaidStatus: "paid",
			AdminEmails:    []string{"site@example.com"},
		}},
		Events: []HostingSnapshotEvent{{
			Kind:      "limit_exceeded",
			Status:    "active",
			Email:     "site@example.com",
			Domain:    "client.example.com",
			Message:   "site storage usage exceeds assigned limit",
			CreatedAt: now,
		}},
		CreatedAt: now,
	}
	if err := store.SaveHostingSnapshot(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}

	hostings := store.ClientHostings(context.Background())
	if len(hostings) != 1 {
		t.Fatalf("hostings = %d, want 1", len(hostings))
	}
	hosting := hostings[0]
	if hosting.ServerDomain != "host.example.com" || hosting.OSName != "linux" || hosting.CPUCores != 4 {
		t.Fatalf("hosting metadata was not preserved: %#v", hosting)
	}
	if hosting.TopCPUProcessName != "sitebrush" || hosting.TopCPUProcessPID != 1234 || hosting.TopCPUProcessPercent != 88.4 {
		t.Fatalf("top cpu process was not preserved: %#v", hosting)
	}
	if len(hosting.ResourceHistory) != 1 || hosting.ResourceHistory[0].CPUUsagePercent != 42.5 || hosting.ResourceHistory[0].TopCPUProcessName != "sitebrush" || hosting.ResourceHistory[0].DiskUsedPercent != 50 {
		t.Fatalf("resource history was not preserved: %#v", hosting.ResourceHistory)
	}
	if len(hosting.Sites) != 1 || !hosting.Sites[0].OverLimit || hosting.Sites[0].OwnerEmail != "site@example.com" {
		t.Fatalf("site metadata was not preserved: %#v", hosting.Sites)
	}
	if len(hosting.Plans) != 1 || hosting.Plans[0].PaidStatus != "paid" || !hosting.Plans[0].IsDefault {
		t.Fatalf("plan metadata was not preserved: %#v", hosting.Plans)
	}
	if len(hosting.Roles) != 2 {
		t.Fatalf("roles = %d, want 2: %#v", len(hosting.Roles), hosting.Roles)
	}
	if len(hosting.Events) != 1 || hosting.Events[0].Kind != "limit_exceeded" {
		t.Fatalf("events were not preserved: %#v", hosting.Events)
	}
	syncEvents := store.RegistrySyncEvents(context.Background(), 10)
	if len(syncEvents) != 1 {
		t.Fatalf("sync events = %d, want 1", len(syncEvents))
	}
	syncEvent := syncEvents[0]
	if !syncEvent.HasSummary || syncEvent.StatusLabel != "принято" {
		t.Fatalf("sync summary missing: %#v", syncEvent)
	}
	if syncEvent.Summary.SiteCount != 1 || syncEvent.Summary.PlanCount != 1 || syncEvent.Summary.RoleCount != 2 || syncEvent.Summary.EventCount != 1 {
		t.Fatalf("sync counts = sites:%d plans:%d roles:%d events:%d", syncEvent.Summary.SiteCount, syncEvent.Summary.PlanCount, syncEvent.Summary.RoleCount, syncEvent.Summary.EventCount)
	}
	if syncEvent.Summary.TopCPUProcessName != "sitebrush" || syncEvent.Summary.TopCPUProcessPercent != 88.4 {
		t.Fatalf("sync top cpu process was not preserved: %#v", syncEvent.Summary)
	}
	if len(syncEvent.Summary.Sites) != 1 || !syncEvent.Summary.Sites[0].OverLimit || syncEvent.Summary.Sites[0].UsedLabel == "" {
		t.Fatalf("sync site summary was not preserved: %#v", syncEvent.Summary.Sites)
	}
	if len(syncEvent.Summary.Plans) != 1 || syncEvent.Summary.Plans[0].QuotaLabel == "" {
		t.Fatalf("sync plan summary was not preserved: %#v", syncEvent.Summary.Plans)
	}
}

func TestRegistrySyncEventsReadsLegacyRowsWithoutSummary(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(context.Background(), `INSERT INTO registry_sync_events(installation_id,status,error,created_at) VALUES('installation-legacy','stored','','2026-06-17T10:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	syncEvents := store.RegistrySyncEvents(context.Background(), 10)
	if len(syncEvents) != 1 {
		t.Fatalf("sync events = %d, want 1", len(syncEvents))
	}
	if syncEvents[0].HasSummary {
		t.Fatalf("legacy event unexpectedly has summary: %#v", syncEvents[0])
	}
	if syncEvents[0].StatusLabel != "принято · старый формат" {
		t.Fatalf("legacy status label = %q", syncEvents[0].StatusLabel)
	}
}

func TestBuildServerViewsMergesDuplicateLocalAndRemoteServer(t *testing.T) {
	localServer := BuildLocalServerView(LocalServerViewInput{
		Sites: []Site{{
			Domain:            "sitebrush.com",
			UsedLabel:         "1 GB",
			LimitLabel:        "40 GB",
			QuotaInput:        "40gb",
			BillingStatusText: "к выставлению",
			BillingBillable:   true,
		}},
		SystemMetrics: []ServerMetricView{
			{Name: "OS", Value: "darwin 15", StatusClass: "hosting-metric-ok"},
			{Name: "CPU", Value: "Apple · 8 ядер", StatusClass: "hosting-metric-ok"},
		},
		MainDomain: "sitebrush.com",
	})
	remoteHosting := ClientHosting{
		InstallationID:       "local:sitebrush.com",
		ServerDomain:         "sitebrush.com",
		ServerStatus:         "IP 203.0.113.10",
		OSName:               "linux",
		OSVersion:            "Debian",
		CPUModel:             "amd64",
		CPUCores:             4,
		CPUUsagePercent:      12,
		LoadAverage:          0.5,
		TopCPUProcessName:    "sitebrush",
		TopCPUProcessPID:     10,
		TopCPUProcessPercent: 7,
		RAMTotalLabel:        "8 GB",
		DiskUsedLabel:        "20 GB",
		DiskFreeLabel:        "20 GB",
		DiskTotalLabel:       "40 GB",
		DiskUsedPercent:      50,
		DiskStatusClass:      "hosting-metric-ok",
		NetworkUptimeLabel:   "100.00%",
		NetworkStatusClass:   "hosting-metric-ok",
		ServerUptimeLabel:    "1 дн.",
		ServerUptimeClass:    "hosting-metric-ok",
		Sites: []ClientHostingSite{{
			Domain:      "sitebrush.com",
			UsedLabel:   "20 GB",
			LimitLabel:  "40 GB",
			AdminEmails: []string{"owner@example.com"},
		}},
		SiteCount:      1,
		TotalUsedLabel: "20 GB",
	}

	servers := BuildServerViews(localServer, []ClientHosting{remoteHosting}, nil, "v1")
	if len(servers) != 1 {
		t.Fatalf("servers = %d, want 1: %#v", len(servers), servers)
	}
	if !servers[0].Local || servers[0].ID != "local" || servers[0].OSLabel != "linux Debian" {
		t.Fatalf("merged server did not keep local badge and remote metrics: %#v", servers[0])
	}
	if len(servers[0].SystemMetrics) == 0 || servers[0].SystemMetrics[0].Name != "CPU" {
		t.Fatalf("merged server metrics were not built from remote hosting: %#v", servers[0].SystemMetrics)
	}
	if len(servers[0].Sites) != 1 || !servers[0].Sites[0].CanEditQuota || servers[0].Sites[0].QuotaInput != "40gb" || servers[0].Sites[0].LimitLabel != "40 GB" {
		t.Fatalf("merged local quota is not editable: %#v", servers[0].Sites)
	}
}

func TestBuildServerViewsPreservesLocalAliasInvoicesOnRegistryMerge(t *testing.T) {
	// Automatic invoices use the historical local:<domain> alias and manual
	// invoices use the permanent installation ID. Both belong to this server.
	now := time.Now().UTC()
	invoices := []Invoice{
		{ID: 1, Number: "automatic", InstallationID: "local:sitebrush.com", CustomerEmail: "owner@example.com", Domain: "sitebrush.com", Currency: "EUR", AmountMinor: 550, Amount: "5.50", Status: "paid", PaidAt: now.Format(time.RFC3339)},
		{ID: 2, Number: "manual", InstallationID: "canonical-local", CustomerEmail: "owner@example.com", Domain: "sitebrush.com", Currency: "EUR", AmountMinor: 300, Amount: "3.00", Status: "issued"},
	}
	local := BuildLocalServerView(LocalServerViewInput{
		InstallationID: "canonical-local",
		MainDomain:     "sitebrush.com",
		Sites: []Site{
			{Domain: "sitebrush.com", AdminEmails: "owner@example.com", UsedBytes: 1_000_000_000},
			{Domain: "new.example.com", AdminEmails: "new@example.com", UsedBytes: 1_000_000_000},
		},
		Invoices: invoices,
		CostPolicy: expenses.ServerPolicy{
			InstallationID: "local", Mode: expenses.ModeActual,
			ActualMonthlyExpenseMinor: 1250, Currency: "EUR", DiskTotalBytes: 10_000_000_000,
		},
	})
	if len(local.Invoices) != 2 {
		t.Fatalf("local invoices were lost before registry merge: %#v", local.Invoices)
	}
	remote := ClientHosting{InstallationID: "canonical-local", ServerDomain: "sitebrush.com", BillingCurrency: "EUR", Sites: []ClientHostingSite{{Domain: "sitebrush.com", OwnerEmail: "owner@example.com"}}}
	servers := BuildServerViews(local, []ClientHosting{remote}, invoices, "v1")
	if len(servers) != 1 {
		t.Fatalf("same installation was not merged: %#v", servers)
	}
	merged := servers[0]
	if !merged.Local || len(merged.Invoices) != 2 || merged.InvoiceCount != 2 || merged.UnpaidInvoiceCount != 1 {
		t.Fatalf("merge lost the automatic or manual invoice: %#v", merged)
	}
	if merged.PaidThisMonthMinor != 550 || merged.BillingOpenLabel != MoneyLabel(300, "EUR") {
		t.Fatalf("merged financial totals are incomplete: paid=%d open=%s", merged.PaidThisMonthMinor, merged.BillingOpenLabel)
	}
	if merged.SiteCount != 2 || len(merged.Sites) != 2 || merged.Sites[1].Domain != "new.example.com" {
		t.Fatalf("registry snapshot removed a locally created site: %#v", merged.Sites)
	}
	if merged.MonthlyCostLabel != local.MonthlyCostLabel || merged.AllocatedMonthLabel != local.AllocatedMonthLabel || merged.MonetizationEnabled != local.MonetizationEnabled {
		t.Fatalf("stale registry policy replaced the local tariff: local=%#v merged=%#v", local, merged)
	}
}

func TestServerClientViewsSortSitesByUsedBytes(t *testing.T) {
	clients := serverClientViewsFromSites([]ServerSiteView{
		{Domain: "small.example.com", OwnerEmail: "owner@example.com", UsedBytes: 10},
		{Domain: "large.example.com", OwnerEmail: "owner@example.com", UsedBytes: 30},
		{Domain: "alpha.example.com", OwnerEmail: "owner@example.com", UsedBytes: 30},
		{Domain: "demo.example.com", OwnerEmail: "demo@example.com", UsedBytes: 40, IsDemo: true},
	})
	if len(clients) != 1 {
		t.Fatalf("clients = %d, want 1: %#v", len(clients), clients)
	}
	got := []string{clients[0].Sites[0].Domain, clients[0].Sites[1].Domain, clients[0].Sites[2].Domain}
	want := []string{"alpha.example.com", "large.example.com", "small.example.com"}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("site order = %#v, want %#v", got, want)
		}
	}
}

func TestServerViewsExcludeDemoSites(t *testing.T) {
	localServer := BuildLocalServerView(LocalServerViewInput{
		Sites: []Site{
			{Domain: "client.example.com", AdminEmails: "client@example.com"},
			{Domain: "demo.example.com", AdminEmails: "demo@example.com", IsDemo: true},
		},
	})
	if localServer.SiteCount != 1 || len(localServer.Sites) != 1 || localServer.Sites[0].Domain != "client.example.com" {
		t.Fatalf("local server sites = %#v, count = %d", localServer.Sites, localServer.SiteCount)
	}
	if localServer.ClientCount != 1 || len(localServer.Clients) != 1 || localServer.Clients[0].Email != "client@example.com" {
		t.Fatalf("local server clients = %#v, count = %d", localServer.Clients, localServer.ClientCount)
	}

	remoteServer := BuildRemoteServerView(ClientHosting{
		InstallationID: "remote",
		Sites: []ClientHostingSite{
			{Domain: "remote.example.com", OwnerEmail: "remote@example.com"},
			{Domain: "demo-remote.example.com", OwnerEmail: "demo@example.com", IsDemo: true},
		},
	}, nil, "v1")
	if remoteServer.SiteCount != 1 || len(remoteServer.Sites) != 1 || remoteServer.Sites[0].Domain != "remote.example.com" {
		t.Fatalf("remote server sites = %#v, count = %d", remoteServer.Sites, remoteServer.SiteCount)
	}
	if remoteServer.ClientCount != 1 || len(remoteServer.Clients) != 1 || remoteServer.Clients[0].Email != "remote@example.com" {
		t.Fatalf("remote server clients = %#v, count = %d", remoteServer.Clients, remoteServer.ClientCount)
	}
}

func TestRemoteServerClientSiteIncludesObservedCertificate(t *testing.T) {
	remoteServer := BuildRemoteServerView(ClientHosting{
		InstallationID: "remote",
		Sites: []ClientHostingSite{{
			Domain:         "client.example.com",
			OwnerEmail:     "client@example.com",
			HTTPSAvailable: true,
			CertExpiresAt:  "2026-09-01T12:00:00Z",
			CertDaysLeft:   22,
		}},
	}, nil, "v1")

	if len(remoteServer.Clients) != 1 || len(remoteServer.Clients[0].Sites) != 1 {
		t.Fatalf("remote clients = %#v", remoteServer.Clients)
	}
	certificateDomains := remoteServer.Clients[0].Sites[0].CertificateDomains
	if len(certificateDomains) != 1 {
		t.Fatalf("certificate domains = %#v", certificateDomains)
	}
	certificate := certificateDomains[0]
	if certificate.Domain != "client.example.com" || !certificate.Valid || certificate.ExpiresAt != "2026-09-01T12:00:00Z" || certificate.Remaining != "22 days" {
		t.Fatalf("certificate = %#v", certificate)
	}
	if certificate.CanRenew {
		t.Fatal("remote certificate must not offer local renewal")
	}
}

func TestClientHostingsWithDemoDomainMarksDisabledConfiguredDemo(t *testing.T) {
	hostings := []ClientHosting{{
		InstallationID: "remote",
		Sites: []ClientHostingSite{
			{Domain: "client.example.com"},
			{Domain: "DEMO.EXAMPLE.COM"},
		},
	}}
	classifiedHostings := ClientHostingsWithDemoDomain(hostings, "demo.example.com")
	if classifiedHostings[0].Sites[0].IsDemo || !classifiedHostings[0].Sites[1].IsDemo {
		t.Fatalf("classified sites = %#v", classifiedHostings[0].Sites)
	}
	if hostings[0].Sites[1].IsDemo {
		t.Fatal("demo classification mutated the prepared registry input")
	}
}

func TestServerSystemMetricViewsQueuePercentAndStatus(t *testing.T) {
	tests := []struct {
		name            string
		loadAverage     float64
		wantValue       string
		wantStatusClass string
		wantPercent     int
	}{
		{name: "full queue is ok", loadAverage: 4, wantValue: "100%", wantStatusClass: "hosting-metric-ok", wantPercent: 100},
		{name: "over full queue warns", loadAverage: 5, wantValue: "125%", wantStatusClass: "hosting-metric-warning", wantPercent: 100},
		{name: "double queue is critical", loadAverage: 9, wantValue: "225%", wantStatusClass: "hosting-metric-danger", wantPercent: 100},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			metrics := ServerSystemMetricViews(ClientHosting{CPUCores: 4, LoadAverage: test.loadAverage})
			var queueMetric ServerMetricView
			for _, metric := range metrics {
				if metric.Name == "Очередь" {
					queueMetric = metric
				}
				if metric.Name == "Disk" {
					t.Fatalf("unexpected Disk metric: %#v", metrics)
				}
			}
			if queueMetric.Name == "" {
				t.Fatalf("queue metric was not found: %#v", metrics)
			}
			if queueMetric.Value != test.wantValue || queueMetric.StatusClass != test.wantStatusClass || queueMetric.Percent != test.wantPercent {
				t.Fatalf("queue metric = %#v, want value=%q status=%q percent=%d", queueMetric, test.wantValue, test.wantStatusClass, test.wantPercent)
			}
		})
	}
}

func TestSaveHostingSnapshotReplacesCurrentRegistryState(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = database.Close()
	})
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	firstSnapshot := HostingSnapshot{
		Version:        1,
		InstallationID: "installation-1",
		OwnerEmail:     "owner@example.com",
		Sites: []HostingSnapshotSite{
			{Domain: "old.example.com", OwnerEmail: "old@example.com", UsedBytes: 1, LimitBytes: 10, AdminEmails: []string{"old@example.com"}},
			{Domain: "keep.example.com", OwnerEmail: "keep@example.com", UsedBytes: 2, LimitBytes: 10, PlanName: "Free", PlanPaidStatus: "free", AdminEmails: []string{"keep@example.com"}},
		},
		Plans: []HostingSnapshotPlan{
			{Name: "Free", QuotaBytes: 10, PaidStatus: "free", IsDefault: true},
			{Name: "Old", QuotaBytes: 20, PaidStatus: "paid"},
		},
		Roles: []HostingSnapshotRole{
			{Email: "old@example.com", Role: "site_admin", Scope: "site", Domain: "old.example.com"},
			{Email: "owner@example.com", Role: "superadmin", Scope: "installation"},
		},
		CreatedAt: "2026-06-17T10:00:00Z",
	}
	if err := store.SaveHostingSnapshot(context.Background(), firstSnapshot); err != nil {
		t.Fatal(err)
	}
	secondSnapshot := firstSnapshot
	secondSnapshot.Sites = []HostingSnapshotSite{
		{Domain: "keep.example.com", OwnerEmail: "keep@example.com", UsedBytes: 12, LimitBytes: 10, PlanName: "Pro", PlanPaidStatus: "paid", AdminEmails: []string{"keep@example.com", "keep@example.com"}},
	}
	secondSnapshot.Plans = []HostingSnapshotPlan{{Name: "Pro", QuotaBytes: 10, PaidStatus: "paid", IsDefault: true}}
	secondSnapshot.Roles = []HostingSnapshotRole{{Email: "keep@example.com", Role: "site_owner", Scope: "site", Domain: "keep.example.com"}}
	secondSnapshot.CreatedAt = "2026-06-17T10:01:00Z"
	if err := store.SaveHostingSnapshot(context.Background(), secondSnapshot); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHostingSnapshot(context.Background(), secondSnapshot); err != nil {
		t.Fatal(err)
	}

	hostings := store.ClientHostings(context.Background())
	if len(hostings) != 1 {
		t.Fatalf("hostings = %d, want 1", len(hostings))
	}
	hosting := hostings[0]
	if len(hosting.Sites) != 1 || hosting.Sites[0].Domain != "keep.example.com" || !hosting.Sites[0].OverLimit || len(hosting.Sites[0].AdminEmails) != 1 {
		t.Fatalf("sites were not replaced idempotently: %#v", hosting.Sites)
	}
	if len(hosting.Plans) != 1 || hosting.Plans[0].Name != "Pro" || hosting.Plans[0].PaidStatus != "paid" {
		t.Fatalf("plans were not replaced idempotently: %#v", hosting.Plans)
	}
	if len(hosting.Roles) != 1 || hosting.Roles[0].Role != "site_owner" {
		t.Fatalf("roles were not replaced idempotently: %#v", hosting.Roles)
	}
}

func TestPartialHostingSnapshotPreservesOnlyKnownUnavailableSites(t *testing.T) {
	ctx := context.Background()
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	snapshot := HostingSnapshot{
		Version: 4, InstallationID: "installation", OwnerEmail: "server@example.org",
		Sites: []HostingSnapshotSite{
			{Domain: "lost.example.org", OwnerEmail: "lost@example.org", UsedBytes: 12},
			{Domain: "healthy.example.org", UsedBytes: 8},
			{Domain: "deleted.example.org", UsedBytes: 9},
		},
		Roles: []HostingSnapshotRole{{Email: "lost@example.org", Role: "site_admin", Scope: "site", Domain: "lost.example.org"}},
	}
	if err := store.SaveHostingSnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot.UnavailableSites = []string{"lost.example.org", "uncreated.example.org"}
	snapshot.Sites = []HostingSnapshotSite{{Domain: "healthy.example.org", UsedBytes: 21}}
	snapshot.Roles = nil
	if err := store.SaveHostingSnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	results := store.ClientHostings(ctx)
	if len(results) != 1 || len(results[0].Sites) != 2 || len(results[0].Roles) != 1 {
		t.Fatalf("partial registry = %#v", results)
	}
	for _, site := range results[0].Sites {
		switch site.Domain {
		case "lost.example.org":
			if site.UsedBytes != 12 || site.OwnerEmail != "lost@example.org" {
				t.Fatal(site)
			}
		case "healthy.example.org":
			if site.UsedBytes != 21 {
				t.Fatal(site)
			}
		default:
			t.Fatal(site)
		}
	}
	snapshot.UnavailableSites = nil
	snapshot.Sites = append(snapshot.Sites, HostingSnapshotSite{Domain: "lost.example.org", UsedBytes: 33})
	if err := store.SaveHostingSnapshot(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	results = store.ClientHostings(ctx)
	if len(results) != 1 || len(results[0].Sites) != 2 || len(results[0].Roles) != 0 {
		t.Fatalf("restored registry = %#v", results)
	}
}

func TestSaveHostingSnapshotTracksCentralPresenceBuckets(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hostingandsupport.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	snapshot := HostingSnapshot{
		Version:          2,
		InstallationKind: InstallationKindDesktop,
		InstallationID:   "desktop-1",
		OwnerEmail:       "owner@example.com",
		ServerIP:         "8.8.8.8",
		Sites:            []HostingSnapshotSite{{Domain: "site.example.com"}},
		CreatedAt:        "2000-01-01T00:00:00Z",
	}
	if err := store.SaveHostingSnapshot(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHostingSnapshot(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertServiceMailRecipient(context.Background(), "desktop-1", "owner@example.com", "verified", "confirmed"); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveClientHostingDomainCheck(context.Background(), ClientHostingDomainCheck{InstallationID: "desktop-1", Domain: "site.example.com", ServerIP: snapshot.ServerIP, DNSMatches: true, Reachable: true, Scheme: "https"}); err != nil {
		t.Fatal(err)
	}
	hostings := store.ClientHostings(context.Background())
	if len(hostings) != 1 {
		t.Fatalf("hostings = %d, want 1", len(hostings))
	}
	hosting := hostings[0]
	if hosting.SnapshotVersion != 2 || hosting.InstallationKind != InstallationKindDesktop {
		t.Fatalf("snapshot identity was not stored: %#v", hosting)
	}
	if hosting.PresenceSlots != 1 {
		t.Fatalf("presence slots = %d, want 1", hosting.PresenceSlots)
	}
	if !hosting.OwnerEmailVerified || len(hosting.Sites) != 1 || !hosting.Sites[0].DNSMatchesServer || !hosting.Sites[0].ReachableByServer {
		t.Fatalf("verification details were not loaded: %#v", hosting)
	}
	lastSeenAt, err := time.Parse(time.RFC3339, hosting.LastSeenAt)
	if err != nil || time.Since(lastSeenAt) > time.Minute {
		t.Fatalf("last seen must use central receipt time, got %q", hosting.LastSeenAt)
	}
}

func TestClassifyClientHostingsPromotesQualifiedDesktopWithVerifiedSitesOnly(t *testing.T) {
	now := time.Date(2026, 7, 23, 12, 0, 0, 0, time.UTC)
	hosting := ClientHosting{
		InstallationID:       "desktop-1",
		SnapshotVersion:      2,
		InstallationKind:     InstallationKindDesktop,
		OwnerEmail:           "owner@example.com",
		OwnerEmailVerified:   true,
		ServerIP:             "8.8.8.8",
		LastSeenAt:           now.Add(-5 * time.Minute).Format(time.RFC3339),
		ObservationStartedAt: now.Add(-7 * 24 * time.Hour).Format(time.RFC3339),
		PresenceSlots:        1900,
		Sites: []ClientHostingSite{
			{Domain: "verified.example.com", UsedBytes: 10, DNSMatchesServer: true, ReachableByServer: true, ReachabilityCheckedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)},
			{Domain: "unverified.example.com", UsedBytes: 20},
		},
	}
	production, temporaryGroups, archived := ClassifyClientHostings([]ClientHosting{hosting}, now)
	if len(production) != 1 || len(temporaryGroups) != 0 || len(archived) != 0 {
		t.Fatalf("classification = production %d, temporary %#v, archived %d", len(production), temporaryGroups, len(archived))
	}
	if len(production[0].Sites) != 1 || production[0].Sites[0].Domain != "verified.example.com" {
		t.Fatalf("production sites = %#v", production[0].Sites)
	}
	if production[0].TotalUsedBytes != 10 {
		t.Fatalf("production used bytes = %d, want 10", production[0].TotalUsedBytes)
	}
}

func TestClassifyClientHostingsKeepsUnqualifiedDesktopTemporaryAndArchivesOldData(t *testing.T) {
	now := time.Date(2026, 7, 23, 12, 0, 0, 0, time.UTC)
	temporary := ClientHosting{
		InstallationID:   "desktop-1",
		SnapshotVersion:  2,
		InstallationKind: InstallationKindDesktop,
		ServerIP:         "1.1.1.1",
		LastSeenAt:       now.Add(-20 * time.Minute).Format(time.RFC3339),
	}
	old := ClientHosting{
		InstallationID:   "desktop-old",
		SnapshotVersion:  2,
		InstallationKind: InstallationKindDesktop,
		ServerIP:         "1.1.1.1",
		LastSeenAt:       now.Add(-25 * time.Hour).Format(time.RFC3339),
	}
	production, temporaryGroups, archived := ClassifyClientHostings([]ClientHosting{temporary, old}, now)
	if len(production) != 0 || len(temporaryGroups) != 1 || len(temporaryGroups[0].Hostings) != 1 || len(archived) != 1 {
		t.Fatalf("classification = production %#v, temporary %#v, archived %#v", production, temporaryGroups, archived)
	}
	reasons := strings.Join(temporaryGroups[0].Hostings[0].QualificationReasons, ",")
	for _, expectedReason := range []string{QualificationReasonObservation, QualificationReasonAvailability, QualificationReasonSnapshotStale, QualificationReasonEmail, QualificationReasonDomain} {
		if !strings.Contains(reasons, expectedReason) {
			t.Fatalf("reasons %q do not contain %q", reasons, expectedReason)
		}
	}
}

func TestPublicTrialSitesUseCreationDeadlineAndBackfillLegacyAssignments(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	createdAt := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	if err := store.CreatePublicTrialSite(context.Background(), "new.example", "https://source.example/", createdAt); err != nil {
		t.Fatal(err)
	}
	if err := store.AssignSite(context.Background(), "legacy.example", 0, "trial"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`UPDATE site_service_assignments SET updated_at=? WHERE domain='legacy.example'`, createdAt.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if err := store.BackfillPublicTrialSites(context.Background()); err != nil {
		t.Fatal(err)
	}
	sites := store.PublicTrialSites(context.Background())
	if len(sites) != 2 {
		t.Fatalf("public trial sites = %#v", sites)
	}
	for _, site := range sites {
		deleteAfter, parseErr := time.Parse(time.RFC3339, site.DeleteAfter)
		if parseErr != nil || !deleteAfter.Equal(createdAt.Add(PublicTrialLifetime)) {
			t.Fatalf("delete after for %s = %q, err=%v", site.Domain, site.DeleteAfter, parseErr)
		}
		if site.Domain == "legacy.example" && site.SourceURL != "" {
			t.Fatalf("legacy source URL = %q, want empty", site.SourceURL)
		}
	}
}

func TestBackfillDoesNotResurrectDeletedOrRegisteredTrial(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	if err := Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	created := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	for _, status := range []string{"deleted", "expired", "registered", "activated", "importing"} {
		domain := status + ".example"
		if err := store.AssignSite(ctx, domain, 0, "trial"); err != nil {
			t.Fatal(err)
		}
		if err := store.CreatePublicTrialSite(ctx, domain, "https://source.example/", created); err != nil {
			t.Fatal(err)
		}
		if _, err := database.ExecContext(ctx, `UPDATE public_trial_sites SET status=? WHERE domain=?`, status, domain); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.BackfillPublicTrialSites(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.BackfillPublicTrialSites(ctx); err != nil {
		t.Fatal(err)
	}
	sites := store.PublicTrialSites(ctx)
	if len(sites) != 5 {
		t.Fatalf("backfill resurrected completed or deleted trial records: %+v", sites)
	}
	for _, site := range sites {
		if site.Status == "active" {
			t.Fatalf("completed trial incorrectly reactivated: %+v", site)
		}
	}
}

func TestBackfillNeverClassifiesOrdinaryFreeSiteAsTrial(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	if err := Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	if err := store.AssignSite(ctx, "ordinary.example", 0, "free"); err != nil {
		t.Fatal(err)
	}
	if err := store.BackfillPublicTrialSites(ctx); err != nil {
		t.Fatal(err)
	}
	if sites := store.PublicTrialSites(ctx); len(sites) != 0 {
		t.Fatalf("ordinary free site became a new temporary site: %+v", sites)
	}
}

func TestPublicTrialSiteReusePreservesArchivedRun(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	firstCreatedAt := time.Date(2026, 9, 12, 10, 0, 0, 0, time.UTC)
	if err := store.CreatePublicTrialSite(context.Background(), "reused.example", "https://first-source.example/", firstCreatedAt); err != nil {
		t.Fatal(err)
	}
	firstRun := store.PublicTrialSites(context.Background())
	if len(firstRun) != 1 || firstRun[0].ID == 0 {
		t.Fatalf("first trial run = %#v", firstRun)
	}
	deletedAt := firstCreatedAt.Add(PublicTrialLifetime)
	if err := store.ArchivePublicTrialSite(context.Background(), firstRun[0].ID, deletedAt); err != nil {
		t.Fatal(err)
	}
	secondCreatedAt := deletedAt.Add(time.Minute)
	if err := store.CreatePublicTrialSite(context.Background(), "reused.example", "https://second-source.example/", secondCreatedAt); err != nil {
		t.Fatal(err)
	}
	runs := store.PublicTrialSites(context.Background())
	if len(runs) != 2 {
		t.Fatalf("trial runs = %#v", runs)
	}
	if runs[0].Status != "active" || runs[0].SourceURL != "https://second-source.example/" || runs[0].DeletedAt != "" {
		t.Fatalf("second trial run = %#v", runs[0])
	}
	if runs[1].Status != "deleted" || runs[1].SourceURL != "https://first-source.example/" || runs[1].DeletedAt != deletedAt.Format(time.RFC3339) {
		t.Fatalf("archived first trial run = %#v", runs[1])
	}
	store.RemoveActivePublicTrialSites(context.Background(), "reused.example")
	archivedRuns := store.PublicTrialSites(context.Background())
	if len(archivedRuns) != 1 || archivedRuns[0].ID != firstRun[0].ID || archivedRuns[0].Status != "deleted" {
		t.Fatalf("archive after registration = %#v", archivedRuns)
	}
}

func TestBillingMigrationPreservesArchivedTrialHistory(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(`CREATE TABLE public_trial_sites(domain TEXT PRIMARY KEY,source_url TEXT,status TEXT,created_at TEXT,delete_after TEXT,deleted_at TEXT,last_error TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO public_trial_sites(domain,source_url,status,created_at,delete_after,deleted_at,last_error) VALUES('reused.example','https://archived.example/','deleted','2026-09-12T10:00:00Z','2026-09-12T10:30:00Z','2026-09-12T10:30:00Z','')`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	if err := store.CreatePublicTrialSite(context.Background(), "reused.example", "https://new.example/", time.Date(2026, 9, 12, 11, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	runs := store.PublicTrialSites(context.Background())
	if len(runs) != 2 || runs[0].Status != "active" || runs[1].Status != "deleted" || runs[1].SourceURL != "https://archived.example/" {
		t.Fatalf("migrated trial history = %#v", runs)
	}
}

func TestAutomaticInvoiceStoresLinesAndIsIdempotentPerServerCycle(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	customer, err := store.EnsureBillingCustomer(context.Background(), "client@example.com", []string{"old@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	invoice := Invoice{
		CustomerID: customer.ID, CustomerEmail: customer.PrimaryEmail,
		InstallationID: "server-1", ServerName: "host.example.com", Domain: "paid.example.com",
		PlanName: "Hosting and support", AmountMinor: 120, Currency: "EUR", Provider: "sitebrush_com",
		PeriodStart: "2026-07-05", PeriodEnd: "2026-08-05", DueAt: "2026-07-12", CommissionBPS: 500,
		Lines: []InvoiceLine{
			{Domain: "paid.example.com", UsedBytes: 600_000_000, BillableMegabytes: 600, ListAmountMinor: 120, TotalAmountMinor: 120},
			{Domain: "bonus.example.com", UsedBytes: 100_000_000, BillableMegabytes: 100, ListAmountMinor: 20, DiscountAmountMinor: 20, Bonus: true},
		},
	}
	created, err := store.CreateInvoice(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID <= 0 || created.PublicToken == "" || created.Amount != "1.20" {
		t.Fatalf("created invoice = %#v", created)
	}
	duplicate, err := store.CreateInvoice(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.ID != created.ID {
		t.Fatalf("duplicate invoice id = %d, want %d", duplicate.ID, created.ID)
	}
	loaded, err := store.InvoiceByPublicToken(context.Background(), created.PublicToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Lines) != 2 || !loaded.Lines[1].Bonus || loaded.Lines[1].DiscountAmountMinor != 20 || loaded.AmountMinor != 120 {
		t.Fatalf("loaded invoice = %#v", loaded)
	}
}

func TestBillingCustomerScheduleTokenAndStripeCommission(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	customer, err := store.EnsureBillingCustomer(context.Background(), "client@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	if customer.AutomaticEnabled {
		t.Fatal("automatic billing must be disabled before the schedule is confirmed")
	}
	token, err := store.NewBillingCustomerAccessToken(context.Background(), customer.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveBillingCustomerSchedule(context.Background(), customer.ID, 5, 7, "Europe/Moscow"); err != nil {
		t.Fatal(err)
	}
	loadedCustomer, err := store.BillingCustomerByAccessToken(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	if !loadedCustomer.AutomaticEnabled || loadedCustomer.InvoiceDay != 5 || loadedCustomer.Timezone != "Europe/Moscow" {
		t.Fatalf("customer schedule = %#v", loadedCustomer)
	}
	invoice, err := store.CreateInvoice(context.Background(), Invoice{CustomerID: customer.ID, CustomerEmail: customer.PrimaryEmail, InstallationID: "server-1", Domain: "site.example.com", Amount: "10.50", AmountMinor: 1050, ServerCostMinor: 1000, PaymentFeeMinor: 50, Currency: "EUR", Provider: "sitebrush_com", PeriodStart: "2026-07-05", CommissionBPS: 500})
	if err != nil {
		t.Fatal(err)
	}
	stripePayment, err := store.RecordBillingPayment(context.Background(), BillingPayment{InvoiceID: invoice.ID, Provider: "stripe", ExternalID: "pi_1", AmountMinor: 1050, Currency: "EUR", CommissionBPS: invoice.CommissionBPS, Status: "paid"})
	if err != nil {
		t.Fatal(err)
	}
	if stripePayment.CommissionMinor != 50 || stripePayment.ServerPayoutMinor != 1000 {
		t.Fatalf("stripe payment = %#v", stripePayment)
	}
	manualPayment, err := store.RecordBillingPayment(context.Background(), BillingPayment{InvoiceID: invoice.ID, Provider: "sitebrush_com", ExternalID: "manual_1", AmountMinor: 1050, Currency: "EUR", CommissionBPS: 500, Status: "paid"})
	if err != nil {
		t.Fatal(err)
	}
	if manualPayment.CommissionMinor != 0 || manualPayment.ServerPayoutMinor != 1050 {
		t.Fatalf("manual payment = %#v", manualPayment)
	}
}

func TestServerCostPolicyAndSnapshotDemoStateRoundTrip(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	firstPolicy, err := store.SaveServerCostPolicy(context.Background(), ServerCostPolicy{
		InstallationID: "local", MonthlyCostMinor: 5000, Currency: "usd", MinimumPriceGBMinor: 250,
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	latestPolicy, err := store.SaveServerCostPolicy(context.Background(), ServerCostPolicy{
		InstallationID: "local", MonthlyCostMinor: 6000, Currency: "USD", MinimumPriceGBMinor: 300,
	})
	if err != nil {
		t.Fatal(err)
	}
	loadedPolicy, found := store.ServerCostPolicy(context.Background(), "local")
	if !found || loadedPolicy.MonthlyCostMinor != 6000 || loadedPolicy.Currency != "USD" || loadedPolicy.EffectiveAt == firstPolicy.EffectiveAt || loadedPolicy.EffectiveAt != latestPolicy.EffectiveAt {
		t.Fatalf("loaded policy = %#v", loadedPolicy)
	}
	snapshot := HostingSnapshot{
		Version: 3, InstallationKind: InstallationKindServer, InstallationID: "server-1",
		MonthlyCostMinor: 7000, BillingCurrency: "GBP", MinimumPriceGBMinor: 350, BillingCostUpdatedAt: "2026-07-23T10:00:00Z",
		Sites: []HostingSnapshotSite{
			{Domain: "demo.example.com", OwnerEmail: "demo@example.com", UsedBytes: 100, IsDemo: true},
			{Domain: "client.example.com", OwnerEmail: "client@example.com", UsedBytes: 200},
		},
	}
	if err := store.SaveHostingSnapshot(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	hostings := store.ClientHostings(context.Background())
	demoFound := false
	if len(hostings) == 1 {
		for _, site := range hostings[0].Sites {
			demoFound = demoFound || (site.Domain == "demo.example.com" && site.IsDemo)
		}
	}
	if len(hostings) != 1 || hostings[0].MonthlyCostMinor != 7000 || hostings[0].BillingCurrency != "GBP" || hostings[0].MinimumPriceGBMinor != 350 || len(hostings[0].Sites) != 2 || !demoFound {
		t.Fatalf("client hosting = %#v", hostings)
	}
}

func TestApplyServerCostViewUsesThirtyPercentBillingCapacity(t *testing.T) {
	server := ServerView{
		ID: "local",
		Sites: []ServerSiteView{
			{Domain: "small.example.com", UsedBytes: 30 * expenses.DecimalGigabyte},
			{Domain: "large.example.com", UsedBytes: 60 * expenses.DecimalGigabyte},
			{Domain: "demo.example.com", UsedBytes: 90 * expenses.DecimalGigabyte, BillingExcluded: true},
		},
	}
	policy := expenses.DefaultServerPolicy("local", 500*expenses.DecimalGigabyte)
	// New installations start with monetization off; this fixture tests the
	// configured billing-capacity formula for an opted-in installation.
	policy.MonetizationMode = "enabled"
	ApplyServerCostView(&server, policy, nil)
	if server.BillingCapacityLabel != "139.7 GB" || server.BillableUsedLabel != "83.8 GB" {
		t.Fatalf("capacity labels = %q / %q", server.BillableUsedLabel, server.BillingCapacityLabel)
	}
	if server.AllocatedMonthLabel != "45.00 EUR" || server.BillingCostPerGBLabel != "0.50 EUR" || server.CapacityUsedPercent != 60 || server.CapacityExceeded {
		t.Fatalf("server expense summary = %+v", server)
	}
}

func TestPurgeDemoBillingRemovesDemoOnlyAndKeepsRealCustomer(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "billing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := Migrate(context.Background(), database); err != nil {
		t.Fatal(err)
	}
	store := Store{DB: database}
	customer, err := store.EnsureBillingCustomer(context.Background(), "demo-user@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	demoInvoice, err := store.CreateInvoice(context.Background(), Invoice{
		CustomerID: customer.ID, CustomerEmail: customer.PrimaryEmail, InstallationID: "server-1",
		Domain: "demo.example.com", AmountMinor: 100, Currency: "EUR", Provider: "sitebrush_com", PeriodStart: "2026-07-01",
		Lines: []InvoiceLine{{Domain: "demo.example.com", TotalAmountMinor: 100, CostShareMinor: 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordBillingPayment(context.Background(), BillingPayment{InvoiceID: demoInvoice.ID, Provider: "sitebrush_com", ExternalID: "demo-payment", AmountMinor: 100, Currency: "EUR", Status: "paid"}); err != nil {
		t.Fatal(err)
	}
	realCustomer, err := store.EnsureBillingCustomer(context.Background(), "real@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	mixedInvoice, err := store.CreateInvoice(context.Background(), Invoice{
		CustomerID: realCustomer.ID, CustomerEmail: realCustomer.PrimaryEmail, InstallationID: "server-2",
		Domain: "real.example.com", AmountMinor: 300, Currency: "EUR", Provider: "sitebrush_com", PeriodStart: "2026-07-01",
		Lines: []InvoiceLine{
			{Domain: "real.example.com", TotalAmountMinor: 200, CostShareMinor: 150},
			{Domain: "demo.example.com", TotalAmountMinor: 100, CostShareMinor: 100},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PurgeDemoBilling(context.Background(), []string{"demo.example.com"}, []string{"demo-user@example.com"}, []string{"real@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InvoiceByID(context.Background(), demoInvoice.ID); err == nil {
		t.Fatal("demo-only invoice still exists")
	}
	loadedMixed, err := store.InvoiceByID(context.Background(), mixedInvoice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedMixed.Lines) != 1 || loadedMixed.Lines[0].Domain != "real.example.com" || loadedMixed.AmountMinor != 200 || loadedMixed.ReserveMinor != 50 {
		t.Fatalf("mixed invoice after purge = %#v", loadedMixed)
	}
	if _, err := store.BillingCustomerByEmail(context.Background(), "demo-user@example.com"); err == nil {
		t.Fatal("orphan demo customer still exists")
	}
}

func TestMailMonitoringMigrationPreservesExistingLedger(t *testing.T) {
	database, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()
	currentSteps := hostingSchemaSteps(ctx, false)
	var legacySteps []migrations.Step
	for _, step := range currentSteps {
		if step.ID == "mail-monitor-001" {
			break
		}
		legacySteps = append(legacySteps, step)
	}
	if len(legacySteps) == len(currentSteps) {
		t.Fatal("mail journal migration boundary is missing")
	}
	if err := migrations.Run(database, "billing-schema-v27", legacySteps); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE TABLE schema_migrations(component TEXT PRIMARY KEY,version INTEGER,updated_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := setSchemaMigrationVersion(ctx, database, "billing", 27); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO server_settings(name,value,updated_at) VALUES('owner_domain','owner.example','')`); err != nil {
		t.Fatal(err)
	}
	if err := CheckMigrationSource(ctx, database); err != nil {
		t.Fatalf("existing migration prefix rejected: %v", err)
	}
	if err := Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, database); err != nil {
		t.Fatalf("second migration is not idempotent: %v", err)
	}
	if err := CheckMigrations(ctx, database); err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := database.QueryRow(`SELECT value FROM server_settings WHERE name='owner_domain'`).Scan(&owner); err != nil || owner != "owner.example" {
		t.Fatal("owner configuration changed", owner, err)
	}
}
