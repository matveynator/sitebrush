// Package publicsite keeps the public HTTP boundary alive independently of writers.
package publicsite

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/matveynator/sitebrush/v2/pkg/requesttiming"
	"github.com/matveynator/sitebrush/v2/pkg/uploadstream"
)

const ProxyHeader = "X-SiteBrush-Public-Contact"
const RemoteHeader = "X-SiteBrush-Public-Remote"
const SchemeHeader = "X-SiteBrush-Public-Scheme"
const MetadataHeader = "X-SiteBrush-Public-Metadata"
const InternalHeader = "X-SiteBrush-Public-Internal"

type requestMetadata struct {
	Headers         http.Header
	Certificates    [][]byte
	SecurityChecked bool `json:",omitempty"`
}

type securityCheckedKey struct{}

// Only a validated private ingress restores this claim. Public headers never
// grant the right to skip an installation's security owners.
func SecurityChecked(request *http.Request) bool {
	checked, _ := request.Context().Value(securityCheckedKey{}).(bool)
	return checked
}

func CheckedRequest(request *http.Request) *http.Request {
	return request.WithContext(context.WithValue(request.Context(), securityCheckedKey{}, true))
}

func forwardingHeaderNames() [5]string {
	return [5]string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"}
}

func proxyMetadata(r *http.Request) string {
	metadata := requestMetadata{SecurityChecked: SecurityChecked(r)}
	for _, name := range forwardingHeaderNames() {
		for _, header := range r.Header.Values(name) {
			if metadata.Headers == nil {
				metadata.Headers = make(http.Header)
			}
			metadata.Headers.Add(name, header)
		}
	}
	if r.TLS != nil {
		for _, certificate := range r.TLS.PeerCertificates {
			metadata.Certificates = append(metadata.Certificates, certificate.Raw)
		}
	}
	if len(metadata.Headers) == 0 && len(metadata.Certificates) == 0 {
		if metadata.SecurityChecked {
			return "eyJTZWN1cml0eUNoZWNrZWQiOnRydWV9"
		}
		return ""
	}
	encoded, _ := json.Marshal(metadata)
	return base64.StdEncoding.EncodeToString(encoded)
}

type Change struct {
	Action  string
	Domain  string
	Address string
}

type State struct {
	revision    uint64
	PolicyReady bool
	Address     string
	Paused      bool
	Draining    bool
}
type stateTask struct {
	enable      State
	next        State
	replace     bool
	checkEnable bool
	reply       chan State
}
type Front struct {
	Guest           func(http.ResponseWriter, *http.Request) bool
	HTTPPort        int
	HTTPSPort       int
	Security        func([]byte) ([]byte, error)
	Throttle        func([]byte) ([]byte, error)
	Policy          func([]byte) ([]byte, error)
	Profiler        func([]byte) ([]byte, error)
	ProfilerSession func([]byte, <-chan struct{}) ([]byte, error)
	ResetPolicy     func() error
	Certificate     func(string) error
	observations    chan string
	pulls           chan observationPull
	events          chan publicObservation
	losses          chan string
	tasks           chan stateTask
	stop            <-chan struct{}
	secret          string
	public          func(http.ResponseWriter, *http.Request, bool) bool
	handler         http.Handler
	proxy           *httputil.ReverseProxy
	backend         http.Handler
}

func NewFront(secret string, public func(http.ResponseWriter, *http.Request, bool) bool, stop <-chan struct{}, admission ...func(http.Handler) http.Handler) *Front {
	front := &Front{pulls: make(chan observationPull, 1), events: make(chan publicObservation, 1024), losses: make(chan string, 64), observations: make(chan string, 64), tasks: make(chan stateTask, 128), stop: stop, secret: secret, public: public}
	front.proxy = newProxy(front)
	front.backend = LimitBackend(front.proxy)
	front.handler = http.HandlerFunc(front.serveHTTP)
	if len(admission) > 0 {
		front.handler = admission[0](front.handler)
	}
	go func() {
		state := State{Paused: true}
		for {
			select {
			case <-stop:
				return
			case task := <-front.tasks:
				if task.replace {
					previousAddress := state.Address
					revision := state.revision + 1
					state = task.next
					state.revision = revision
					if state.Paused && state.Address == "" {
						state.Address = previousAddress
					}
				}
				if task.checkEnable && task.enable.revision == state.revision && task.enable.Address == state.Address && !state.Paused {
					state.PolicyReady = true
				}
				task.reply <- state
			}
		}
	}()
	go front.observeCertificates()
	go front.deliverObservations()
	return front
}
func (front *Front) exchange(next *State) (State, error) {
	reply := make(chan State, 1)
	task := stateTask{reply: reply}
	if next != nil {
		task.next, task.replace = *next, true
	}
	select {
	case front.tasks <- task:
	case <-front.stop:
		return State{}, errors.New("public server stopped")
	}
	select {
	case state := <-reply:
		return state, nil
	case <-front.stop:
		return State{}, errors.New("public server stopped")
	}
}
func (front *Front) Current() (State, error) { return front.exchange(nil) }
func (front *Front) PolicyEnabled() error {
	state, err := front.exchange(nil)
	if err != nil {
		return err
	}
	return front.enablePolicy(state)
}
func (front *Front) Set(address string, paused bool) error {
	if !paused && front.ResetPolicy != nil {
		if err := front.ResetPolicy(); err != nil {
			return err
		}
	}
	_, err := front.exchange(&State{Address: address, Paused: paused, Draining: paused && address == ""})
	if err == nil {
		stage := "loading"
		if paused {
			stage = "paused"
		}
		log.Printf("PUBLIC policy state=%s address=%q reason=publisher-state-changed", stage, address)
	}
	return err
}
func (front *Front) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if uploadstream.IsFileUploadRequest(r) {
		uploadstream.StartTrace(w, r)
		uploadstream.Log(r, "received", 0)
	}
	front.handler.ServeHTTP(w, r)
}

func (front *Front) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if front.Guest != nil && front.Guest(w, r) {
		return
	}
	started := requesttiming.Start(r)
	state, err := front.exchange(nil)
	requesttiming.Finish(r, requesttiming.FrontState, started)
	if err != nil {
		http.Error(w, "server unavailable", http.StatusServiceUnavailable)
		return
	}
	if !state.Paused && !state.PolicyReady && !installationHost(r.Host) && !strings.HasPrefix(r.URL.Path, "/.well-known/acme-challenge/") {
		requesttiming.Route(r, requesttiming.PolicyLoading)
		w.Header().Set("Retry-After", "2")
		http.Error(w, "site policy is loading", http.StatusServiceUnavailable)
		return
	}
	if front.public(w, r, state.Paused) {
		return
	}
	// While accepted writes finish, reads may still need their current policy
	// owner. After its snapshot is durable, replacement needs no database contact.
	readDuringDrain := state.Draining && (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.RawQuery == "" && r.Header.Get("Upgrade") == ""
	if state.Address == "" || state.Paused && !readDuringDrain {
		w.Header().Set("Retry-After", "2")
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if uploadstream.IsFileUploadRequest(r) || uploadstream.IsMCPPost(r) {
		if err := uploadstream.BoundIdle(w, r); err == nil {
			defer uploadstream.ClearReadDeadline(w)
		}
	}
	r = r.WithContext(context.WithValue(r.Context(), proxyServerHeaderKey{}, w.Header().Get("Server")))
	target := &proxyTarget{url: url.URL{Scheme: "http", Host: state.Address}, started: requesttiming.Start(r)}
	r = r.WithContext(context.WithValue(r.Context(), proxyTargetKey{}, target))
	requesttiming.Route(r, requesttiming.ProxyApplication)
	front.backend.ServeHTTP(w, r)
}

func installationHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	return net.ParseIP(host) != nil || strings.EqualFold(host, "localhost")
}

type proxyTargetKey struct{}
type proxyTarget struct {
	url     url.URL
	started time.Time
}
type proxyServerHeaderKey struct{}

// ReverseProxy may report an upgrade error after ModifyResponse has already
// observed the backend headers. Both callbacks run on the request's handler.
func finishProxyBackendTiming(request *http.Request) {
	target, ok := request.Context().Value(proxyTargetKey{}).(*proxyTarget)
	if !ok || target.started.IsZero() {
		return
	}
	requesttiming.Finish(request, requesttiming.ProxyBackend, target.started)
	target.started = time.Time{}
}

// net/http owns transport synchronization. The selected address still comes
// exclusively from the Front.State owner and remains local to this request.
func newProxy(front *Front) *httputil.ReverseProxy {
	transport := &http.Transport{
		DialContext:  (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns: 1024, MaxIdleConnsPerHost: 1024,
		IdleConnTimeout: 90 * time.Second,
	}
	return &httputil.ReverseProxy{Transport: transport, Rewrite: func(request *httputil.ProxyRequest) {
		target := request.In.Context().Value(proxyTargetKey{}).(*proxyTarget)
		request.SetURL(&target.url)
		request.Out.Host = request.In.Host
		request.Out.Header.Del("Forwarded")
		request.Out.Header.Del("X-Forwarded-For")
		request.Out.Header.Del("X-Forwarded-Host")
		request.Out.Header.Del("X-Forwarded-Proto")
		request.Out.Header.Del(InternalHeader)
		started := requesttiming.Start(request.In)
		metadata := proxyMetadata(request.In)
		requesttiming.Finish(request.In, requesttiming.ProxyMetadata, started)
		if metadata == "" {
			request.Out.Header.Del(MetadataHeader)
		} else {
			request.Out.Header.Set(MetadataHeader, metadata)
		}
		request.Out.Header.Set(ProxyHeader, front.secret)
		request.Out.Header.Set(RemoteHeader, request.In.RemoteAddr)
		scheme := "http"
		if request.In.TLS != nil {
			scheme = "https"
		}
		request.Out.Header.Set(SchemeHeader, scheme)
	}, ModifyResponse: func(response *http.Response) error {
		if response.Request != nil {
			finishProxyBackendTiming(response.Request)
			if uploadstream.IsFileUploadRequest(response.Request) {
				uploadstream.Log(response.Request, "proxied_response", response.StatusCode)
			}
		}
		response.Header.Del("Server")
		if response.Request != nil {
			if software, _ := response.Request.Context().Value(proxyServerHeaderKey{}).(string); software == "SiteBrush" {
				response.Header.Set("Server", "SiteBrush")
			}
		}
		return nil
	}, ErrorHandler: func(writer http.ResponseWriter, request *http.Request, proxyError error) {
		finishProxyBackendTiming(request)
		if uploadstream.IsFileUploadRequest(request) {
			uploadstream.Log(request, "proxy_error", http.StatusServiceUnavailable)
		}
		if !front.public(writer, request, true) {
			http.Error(writer, "temporarily unavailable", http.StatusServiceUnavailable)
		}
	}}
}

// RestoreRequest accepts forwarding claims only from this launcher's private contact.
func RestoreRequest(next http.Handler, secret string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if secret == "" || err != nil || !net.ParseIP(host).IsLoopback() || subtle.ConstantTimeCompare([]byte(r.Header.Get(ProxyHeader)), []byte(secret)) != 1 {
			http.NotFound(w, r)
			return
		}
		r.RemoteAddr = r.Header.Get(RemoteHeader)
		r.URL.Scheme = r.Header.Get(SchemeHeader)
		for _, name := range forwardingHeaderNames() {
			r.Header.Del(name)
		}
		if r.URL.Scheme == "https" {
			r.TLS = &tls.ConnectionState{}
		}
		if encoded := r.Header.Get(MetadataHeader); encoded != "" {
			decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
			var metadata requestMetadata
			if decodeErr != nil || json.Unmarshal(decoded, &metadata) != nil {
				http.Error(w, "invalid public request", http.StatusBadRequest)
				return
			}
			if metadata.SecurityChecked {
				r = CheckedRequest(r)
			}
			for _, name := range forwardingHeaderNames() {
				for _, header := range metadata.Headers.Values(name) {
					r.Header.Add(name, header)
				}
			}
			if r.TLS != nil {
				for _, encodedCertificate := range metadata.Certificates {
					certificate, parseErr := x509.ParseCertificate(encodedCertificate)
					if parseErr != nil {
						http.Error(w, "invalid client certificate", http.StatusBadRequest)
						return
					}
					r.TLS.PeerCertificates = append(r.TLS.PeerCertificates, certificate)
				}
			}
		}
		r.Header.Del(MetadataHeader)
		r.Header.Del(ProxyHeader)
		r.Header.Del(RemoteHeader)
		r.Header.Del(SchemeHeader)
		next.ServeHTTP(w, r)
	})
}

func (front *Front) ObserveTLS(domain string) {
	select {
	case front.observations <- domain:
	default:
	}
}
func (front *Front) observeCertificates() {
	defer front.proxy.Transport.(*http.Transport).CloseIdleConnections()
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		select {
		case <-front.stop:
			return
		case domain := <-front.observations:
			state, err := front.exchange(nil)
			if err != nil || state.Paused || state.Address == "" {
				continue
			}
			address := url.URL{Scheme: "http", Host: state.Address, Path: "/.well-known/sitebrush-public-tls", RawQuery: url.Values{"domain": {domain}}.Encode()}
			request, err := http.NewRequest(http.MethodGet, address.String(), nil)
			if err != nil {
				continue
			}
			request.Header.Set(InternalHeader, front.secret)
			request.Header.Set(ProxyHeader, front.secret)
			request.Header.Set(RemoteHeader, "127.0.0.1:0")
			request.Header.Set(SchemeHeader, "http")
			response, err := client.Do(request)
			if err == nil {
				response.Body.Close()
			}
		}
	}
}
