package publicsite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/matveynator/sitebrush/v2/pkg/requesttiming"
	"golang.org/x/net/websocket"
)

func TestServerSoftwareTracksSiteStealthPolicy(t *testing.T) {
	header := make(http.Header)
	for _, test := range []struct {
		decision Decision
		want     string
	}{
		{Decision{Found: true}, "SiteBrush"},
		{Decision{Found: true, Stealth: true}, ""},
		{Decision{Known: true}, ""},
		{Decision{}, ""},
		{Decision{Found: true}, "SiteBrush"},
	} {
		header.Set("Server", "SiteBrush/secret-version")
		ApplyServerHeader(header, test.decision)
		if actual := header.Get("Server"); actual != test.want {
			t.Fatal(actual, test.want)
		}
	}
}

func TestProxyNormalizesServerSoftwareWithoutLeakingBackendVersion(t *testing.T) {
	proxy := newProxy(&Front{})
	for _, software := range []string{"SiteBrush", ""} {
		request := httptest.NewRequest(http.MethodGet, "https://example.org/", nil)
		request = request.WithContext(context.WithValue(request.Context(), proxyServerHeaderKey{}, software))
		response := &http.Response{Header: make(http.Header), Request: request}
		response.Header.Set("Server", "backend/123")
		if err := proxy.ModifyResponse(response); err != nil {
			t.Fatal(err)
		}
		if response.Header.Get("Server") != software || strings.Contains(response.Header.Get("Server"), "/") {
			t.Fatal(response.Header)
		}
	}
}

func TestProxyBackendTimingExcludesWebSocketLifetime(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	backend := httptest.NewServer(websocket.Handler(func(connection *websocket.Conn) {
		var message string
		_ = websocket.Message.Receive(connection, &message)
	}))
	defer backend.Close()
	front := &Front{}
	proxy := newProxy(front)
	collector := requesttiming.New(stop)
	server := httptest.NewServer(collector.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := proxyTarget{url: url.URL{Scheme: "http", Host: backend.Listener.Addr().String()}, started: requesttiming.Start(r)}
		proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxyTargetKey{}, target)))
	})))
	defer server.Close()
	started := time.Now()
	connection, err := websocket.Dial("ws"+strings.TrimPrefix(server.URL, "http"), "", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		report, err := collector.Snapshot(stop)
		if err != nil {
			t.Fatal(err)
		}
		backend := report.Stages[requesttiming.ProxyBackend]
		session := report.Stages[requesttiming.UpgradeSessionLifetime]
		if session.Count == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if backend.Count != 1 || backend.Statuses[101] != 1 || backend.TotalNS+session.TotalNS > uint64(time.Since(started)+10*time.Millisecond) {
			t.Fatal("proxy timing includes the WebSocket lifetime", backend.Count, backend.TotalNS, session.TotalNS)
		}
		return
	}
	t.Fatal("WebSocket session was not measured")
}
