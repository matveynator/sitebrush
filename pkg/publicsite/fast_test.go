package publicsite

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLegacyPolicyFailsClosedUntilOwnerRefresh(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	defer close(stop)
	path := PolicyPath(root, "legacy.test")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"Domain":"legacy.test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := NewCatalog(root, stop)
	if err := catalog.SetMemory(true); err != nil {
		t.Fatal(err)
	}
	if decision := catalog.Lookup(Lookup{Host: "legacy.test"}); !decision.Known || decision.Found {
		t.Fatalf("legacy policy was admitted: %+v", decision)
	}
	if err := Write(root, Policy{Domain: "legacy.test"}); err != nil {
		t.Fatal(err)
	}
	if err := catalog.Reload("legacy.test"); err != nil {
		t.Fatal(err)
	}
	if decision := catalog.Lookup(Lookup{Host: "legacy.test"}); !decision.Found {
		t.Fatalf("refreshed policy remains unavailable: %+v", decision)
	}
}

func TestMemoryCatalogTrustRevocationAndBarrier(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	defer close(stop)
	owner := Policy{Domain: "owner.test", ServerIPs: []TrustedIP{{Address: "192.0.2.1"}}}
	site := Policy{Domain: "site.test", Aliases: []string{"alias.test"}, AllowedIPs: []string{"198.51.100.0/24"}, TrustedIPs: []TrustedIP{{Address: "203.0.113.1", Expires: time.Now().Add(time.Hour).Unix()}, {Address: "203.0.113.2", Expires: 1}}}
	for _, policy := range []Policy{owner, site} {
		if err := Write(root, policy); err != nil {
			t.Fatal(err)
		}
	}
	catalog := NewCatalog(root, stop)
	if err := catalog.SetMemory(true); err != nil {
		t.Fatal(err)
	}
	// Removing the metadata directory proves the read path does not touch disk.
	directory := filepath.Dir(PolicyPath(root, site.Domain))
	if err := os.Rename(directory, directory+".held"); err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"192.0.2.1", "198.51.100.4", "203.0.113.1"} {
		if decision := catalog.Lookup(Lookup{Host: "alias.test", ClientIP: address}); !decision.Found || !decision.LoadTrusted {
			t.Fatalf("%s: %+v", address, decision)
		}
	}
	if catalog.Lookup(Lookup{Host: "site.test", ClientIP: "203.0.113.2"}).LoadTrusted {
		t.Fatal("expired login trusted")
	}
	if catalog.Lookup(Lookup{Host: "owner.test", ClientIP: "198.51.100.4"}).LoadTrusted {
		t.Fatal("site administrator trusted on another site")
	}
	if err := os.Rename(directory+".held", directory); err != nil {
		t.Fatal(err)
	}
	if err := SetBlocked(root, site.Domain, true); err != nil {
		t.Fatal(err)
	}
	if err := catalog.Block(site.Domain); err != nil {
		t.Fatal(err)
	}
	if decision := catalog.Lookup(Lookup{Host: "alias.test"}); decision.Found || !decision.Known {
		t.Fatal("barrier did not close alias", decision)
	}
	owner.ServerIPs = nil
	if err := Write(root, owner); err != nil {
		t.Fatal(err)
	}
	if err := catalog.Reload(owner.Domain); err != nil {
		t.Fatal(err)
	}
	site.Aliases = nil
	site.AllowedIPs = nil
	site.TrustedIPs = nil
	if err := Write(root, site); err != nil {
		t.Fatal(err)
	}
	if err := catalog.Reload(site.Domain); err != nil {
		t.Fatal(err)
	}
	if catalog.Lookup(Lookup{Host: "alias.test"}).Found {
		t.Fatal("removed alias retained access")
	}
	if catalog.Lookup(Lookup{Host: "site.test"}).Found {
		t.Fatal("snapshot opened before durable barrier was released")
	}
	if err := SetBlocked(root, site.Domain, false); err != nil {
		t.Fatal(err)
	}
	if catalog.Lookup(Lookup{Host: "site.test"}).Found {
		t.Fatal("disk barrier removal opened unacknowledged metadata")
	}
	if err := catalog.Open(site.Domain); err != nil {
		t.Fatal(err)
	}
	if decision := catalog.Lookup(Lookup{Host: "site.test", ClientIP: "192.0.2.1"}); !decision.Found || decision.LoadTrusted {
		t.Fatal("owner trust not revoked", decision)
	}
	if err := catalog.SetMemory(false); err != nil {
		t.Fatal(err)
	}
	if !catalog.Lookup(Lookup{Host: "site.test"}).Found {
		t.Fatal("legacy policy fallback failed")
	}
}

func TestPublishedFileCanFinishAfterItsRootsRetire(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	defer close(stop)
	const domain = "site.test"
	const body = "published content"
	staticDirectory := filepath.Join(root, "storage", "static", domain)
	if err := os.MkdirAll(staticDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDirectory, "page.html"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Write(root, Policy{Domain: domain}); err != nil {
		t.Fatal(err)
	}
	catalog := NewCatalog(root, stop, RuntimeOptions{Root: root, StorageName: func(domain string) string { return domain }})
	if err := catalog.SetMemory(true); err != nil {
		t.Fatal(err)
	}
	decision := catalog.Lookup(Lookup{Host: domain, Path: "/page.html"})
	file, err := catalog.OpenPublished(decision, "page.html", "")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := catalog.Reload(domain); err != nil {
		t.Fatal(err)
	}
	select {
	case <-decision.generation.released:
	default:
		t.Fatal("open stream still holds a retired root")
	}
	if rejected, err := catalog.OpenPublished(decision, "page.html", ""); err == nil {
		rejected.Close()
		t.Fatal("retired policy admitted a new file")
	}
	served, err := io.ReadAll(file)
	if err != nil || string(served) != body {
		t.Fatalf("admitted file returned %q: %v", served, err)
	}
}

func TestHTMLStreamsConditionalAndRangeResponses(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "page.html")
	original := "<html><body>" + strings.Repeat("published ", 3000) + "</body></html>"
	if err := os.WriteFile(filename, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	script := "<script>bootstrap()</script>"
	expected := strings.Replace(original, "<html>", "<html>"+script, 1)
	response := httptest.NewRecorder()
	if err := HTML(response, httptest.NewRequest("GET", "http://site.test/", nil), file, script, "test"); err != nil {
		t.Fatal(err)
	}
	if response.Body.String() != expected {
		t.Fatal("stream changed published bytes")
	}
	for _, method := range []string{"GET", "HEAD"} {
		request := httptest.NewRequest(method, "http://site.test/", nil)
		request.Header.Set("If-None-Match", response.Header().Get("ETag"))
		notModified := httptest.NewRecorder()
		if err := HTML(notModified, request, file, script, "test"); err != nil {
			t.Fatal(err)
		}
		if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
			t.Fatal("conditional response", notModified.Code)
		}
	}
	request := httptest.NewRequest("GET", "http://site.test/", nil)
	insertion := strings.Index(expected, "<script>")
	request.Header.Set("Range", "bytes="+strings.Join([]string{strconv.Itoa(insertion - 3), strconv.Itoa(insertion + len(script) + 3)}, "-"))
	ranged := httptest.NewRecorder()
	if err := HTML(ranged, request, file, script, "test"); err != nil {
		t.Fatal(err)
	}
	if ranged.Code != http.StatusPartialContent || ranged.Body.String() != expected[insertion-3:insertion+len(script)+4] {
		t.Fatal("range across insertion failed")
	}
}

func TestPublicFrontWaitsForPolicyBeforeServingSiteHost(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	front := NewFront("secret", func(writer http.ResponseWriter, request *http.Request, paused bool) bool {
		if request.URL.Path == "/.well-known/acme-challenge/token" {
			writer.WriteHeader(http.StatusNoContent)
			return true
		}
		return false
	}, stop)
	if err := front.Set("127.0.0.1:12345", false); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	front.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://site.test/", nil))
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "2" {
		t.Fatalf("policy startup response=%d retry=%q", response.Code, response.Header().Get("Retry-After"))
	}
	challenge := httptest.NewRecorder()
	front.ServeHTTP(challenge, httptest.NewRequest(http.MethodGet, "http://site.test/.well-known/acme-challenge/token", nil))
	if challenge.Code != http.StatusNoContent {
		t.Fatalf("ACME challenge was blocked during policy startup: %d", challenge.Code)
	}
}

func TestObservationsRetainAcknowledgedBoundaryAndDropLater(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	front := NewFront("secret", func(http.ResponseWriter, *http.Request, bool) bool { return false }, stop)
	if err := front.Set("127.0.0.1:12345", false); err != nil {
		t.Fatal(err)
	}
	if err := front.PolicyEnabled(); err != nil {
		t.Fatal(err)
	}
	pull := func(ack uint64) Observations {
		encoded, _ := json.Marshal(ObservationRequest{Address: "127.0.0.1:12345", Ack: ack})
		response, err := front.PullObservations(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var envelope Observations
		if err := json.Unmarshal(response, &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope
	}
	front.Observe("site.test", struct{ Sequence int }{1})
	first := pull(0)
	deadline := time.Now().Add(2 * time.Second)
	for len(first.Events) == 0 && time.Now().Before(deadline) {
		first = pull(first.Batch)
	}
	if len(first.Events) != 1 {
		t.Fatal("first observation missing")
	}
	for index := 2; index < 10000; index++ {
		if front.ObservationAvailable("site.test") {
			front.Observe("site.test", struct{ Sequence int }{index})
		}
	}
	replay := pull(0)
	if string(replay.Events[0]) != string(first.Events[0]) || replay.Batch != first.Batch || len(replay.Events) != 1 {
		t.Fatal("in-flight batch changed")
	}
	next := pull(first.Batch)
	if next.Batch == first.Batch || len(next.Events) > 64 {
		t.Fatal("invalid acknowledged batch")
	}
	total := len(next.Events)
	lost := len(next.LostDomains) > 0
	for index := 0; index < 40 && !lost; index++ {
		next = pull(next.Batch)
		total += len(next.Events)
		lost = len(next.LostDomains) > 0
	}
	if !lost || total == 0 {
		t.Fatal("overload failed to retain accepted observations and mark losses")
	}
	if !next.Incomplete || next.DroppedMinimum == 0 {
		t.Fatal("overload omitted its explicit lower-bound loss counter", next)
	}
	if _, err := front.PullObservations([]byte("invalid")); err == nil {
		t.Fatal("invalid observation request accepted")
	}
}

func TestFrozenCatalogResolvesPinnedFolderLinksAndHidesNewAssets(t *testing.T) {
	for _, memory := range []bool{false, true} {
		t.Run(strconv.FormatBool(memory), func(t *testing.T) {
			root := t.TempDir()
			stop := make(chan struct{})
			defer close(stop)
			policy := Policy{Domain: "frozen.test", Frozen: true, Versioned: true, Chroots: []Chroot{{Path: "/downloads", Directory: "builds"}}, ChrootAliases: map[string]string{"builds/latest": "builds/943"}, ChrootVersions: map[string]string{"builds/943/index.html": "html-version", "builds/943/app.zip": "zip-version"}, ChrootListings: map[string][]string{"builds/943": {"app.zip", "index.html"}}}
			if err := Write(root, policy); err != nil {
				t.Fatal(err)
			}
			catalog := NewCatalog(root, stop)
			if memory {
				if err := catalog.SetMemory(true); err != nil {
					t.Fatal(err)
				}
			}
			selected := catalog.Lookup(Lookup{Host: policy.Domain, Path: "/downloads/latest/"})
			if selected.Hidden || selected.ChrootVersion != "html-version" || selected.ChrootName != "index.html" {
				t.Fatalf("lost pinned directory index: %+v", selected)
			}
			if missing := catalog.Lookup(Lookup{Host: policy.Domain, Path: "/downloads/new.zip"}); !missing.Hidden {
				t.Fatal("new live file was exposed")
			}
			policy.Frozen = false
			policy.Versioned = false
			policy.Hidden = map[string]bool{"chroot\x00builds/new": true}
			if err := Write(root, policy); err != nil {
				t.Fatal(err)
			}
			if err := catalog.Reload(policy.Domain); err != nil {
				t.Fatal(err)
			}
			if hidden := catalog.Lookup(Lookup{Host: policy.Domain, Path: "/downloads/new/child.zip"}); !hidden.Hidden {
				t.Fatal("hidden directory link exposed a child")
			}
		})
	}
}

func TestAdministratorSessionRoutingSeparatesServerPrivileges(t *testing.T) {
	for _, memory := range []bool{false, true} {
		t.Run(strconv.FormatBool(memory), func(t *testing.T) {
			root := t.TempDir()
			stop := make(chan struct{})
			defer close(stop)
			policy := Policy{Domain: "site.test", Aliases: []string{"alias.test"}, AdministratorSessions: []AdministratorSession{
				{Hash: "active", Expires: time.Now().Add(time.Hour).Unix()},
				{Hash: "expired", Expires: 1},
				{Hash: "restricted", Expires: time.Now().Add(time.Hour).Unix(), IPRestricted: true, AllowedIPs: []string{"192.0.2.0/24"}},
				{Hash: "deny-all", Expires: time.Now().Add(time.Hour).Unix(), IPRestricted: true},
			}}
			if err := Write(root, policy); err != nil {
				t.Fatal(err)
			}
			catalog := NewCatalog(root, stop)
			if err := catalog.SetMemory(memory); err != nil {
				t.Fatal(err)
			}
			for _, scenario := range []struct {
				hash, host, address string
				administrator       bool
			}{
				{"active", "site.test", "198.51.100.1", true},
				{"active", "alias.test", "198.51.100.1", true},
				{"active", "foreign.test", "198.51.100.1", false},
				{"", "site.test", "198.51.100.1", false},
				{"unknown", "site.test", "198.51.100.1", false},
				{"expired", "site.test", "198.51.100.1", false},
				{"restricted", "site.test", "192.0.2.4", true},
				{"restricted", "site.test", "198.51.100.1", false},
				{"deny-all", "site.test", "192.0.2.4", false},
			} {
				decision := catalog.Lookup(Lookup{Host: scenario.host, SessionHash: scenario.hash, ClientIP: scenario.address})
				if decision.Administrator != scenario.administrator || decision.Owner {
					t.Fatalf("%+v: %+v", scenario, decision)
				}
			}
			policy.AdministratorSessions = nil
			if err := Write(root, policy); err != nil {
				t.Fatal(err)
			}
			if err := catalog.Reload(policy.Domain); err != nil {
				t.Fatal(err)
			}
			if catalog.Lookup(Lookup{Host: "alias.test", SessionHash: "active"}).Administrator {
				t.Fatal("revoked session retained its route")
			}
		})
	}
}
