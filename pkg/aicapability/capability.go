// Package aicapability implements the universal, scoped external AI editor protocol.
package aicapability

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	ScopeRead      = "read"
	ScopeWrite     = "write"
	ScopePublish   = "publish"
	ScopeAnalytics = "analytics"
)

type Manifest struct {
	Name             string           `json:"name"`
	Protocol         string           `json:"protocol"`
	Instructions     string           `json:"instructions"`
	OpenAPIURL       string           `json:"openapi_url"`
	DocumentationURL string           `json:"documentation_url"`
	AuthorizationURL string           `json:"authorization_url,omitempty"`
	MCPURL           string           `json:"mcp_url,omitempty"`
	APIBase          string           `json:"api_base"`
	Domain           string           `json:"domain"`
	PagePath         string           `json:"page_path,omitempty"`
	Task             string           `json:"task,omitempty"`
	Scopes           []string         `json:"scopes"`
	Limits           map[string]int64 `json:"limits"`
	Operations       []string         `json:"operations"`
}

type Capability struct {
	ID       string    `json:"id"`
	Domain   string    `json:"domain"`
	Owner    string    `json:"owner,omitempty"`
	Scopes   []string  `json:"scopes"`
	Revoked  bool      `json:"revoked"`
	Created  time.Time `json:"created"`
	PagePath string    `json:"page_path,omitempty"`
	Task     string    `json:"task,omitempty"`
}

type Session struct {
	Done         <-chan struct{} `json:"-"`
	Token        string          `json:"token"`
	CapabilityID string          `json:"capability_id"`
	Domain       string          `json:"domain"`
	Owner        string          `json:"owner,omitempty"`
	Scopes       []string        `json:"scopes"`
	Created      time.Time       `json:"created"`
	Expires      time.Time       `json:"expires"`
	Resource     string          `json:"-"`
	ClientID     string          `json:"-"`
	OAuthFamily  string          `json:"-"`
}

type SessionInfo struct {
	ID           string    `json:"id"`
	CapabilityID string    `json:"capability_id"`
	Domain       string    `json:"domain"`
	Owner        string    `json:"owner,omitempty"`
	Scopes       []string  `json:"scopes"`
	Created      time.Time `json:"created"`
	Expires      time.Time `json:"expires"`
}

type managerRequest struct {
	offset, limit int
	kind          string
	domain        string
	owner         string
	scopes        []string
	token         string
	capability    Capability
	session       Session
	sessionID     string
	duration      time.Duration
	newScopes     []string
	pagePath      string
	task          string
	sessions      []SessionInfo
	reply         chan managerResponse
	oauth         *oauthRequest
}

type managerResponse struct {
	total        int
	pairing      Pairing
	capability   Capability
	capabilities []Capability
	session      Session
	sessions     []SessionInfo
	ok           bool
	err          error
	oauth        OAuthResult
}

// Only the manager owns stored grants. Every reply receives independent nested
// slices; retaining a returned Session must never grant write access to scopes.
func (request managerRequest) respond(response managerResponse) {
	response.capability.Scopes = append([]string(nil), response.capability.Scopes...)
	response.session.Scopes = append([]string(nil), response.session.Scopes...)
	response.pairing.RequestedScopes = append([]string(nil), response.pairing.RequestedScopes...)
	response.oauth.Client.RedirectURIs = append([]string(nil), response.oauth.Client.RedirectURIs...)
	response.oauth.Pairing.RequestedScopes = append([]string(nil), response.oauth.Pairing.RequestedScopes...)
	response.oauth.Session.Scopes = append([]string(nil), response.oauth.Session.Scopes...)
	response.oauth.Capability.Scopes = append([]string(nil), response.oauth.Capability.Scopes...)
	capabilities := append([]Capability(nil), response.capabilities...)
	for index, capability := range response.capabilities {
		capability.Scopes = append([]string(nil), capability.Scopes...)
		capabilities[index] = capability
	}
	response.capabilities = capabilities
	sessions := append([]SessionInfo(nil), response.sessions...)
	for index, session := range response.sessions {
		session.Scopes = append([]string(nil), session.Scopes...)
		sessions[index] = session
	}
	response.sessions = sessions
	request.reply <- response
}

type Manager struct {
	done              chan struct{}
	requests          chan managerRequest
	stop              chan struct{}
	storage           Storage
	resolve           func(string) (*Manager, error)
	domains           func() []string
	ownedCapabilities map[string]Capability
	ownedOAuth        *oauthState
	loadError         error
}

func NewManager() *Manager {
	return newManager()
}

func newManager() *Manager {
	manager := &Manager{requests: make(chan managerRequest), stop: make(chan struct{})}
	manager.done = make(chan struct{})
	go manager.run()
	return manager
}

func (manager *Manager) run() {
	defer close(manager.done)
	capabilities := map[string]Capability{}
	sessions := map[string]Session{}
	sessionStops := map[string]chan struct{}{}
	clock := time.NewTicker(time.Second)
	defer clock.Stop()
	defer func() {
		if closer, ok := manager.storage.(interface{ Close() }); ok {
			closer.Close()
		}
	}()
	defer func() {
		for _, stop := range sessionStops {
			close(stop)
		}
	}()
	pairings := map[string]pairingState{}
	oauth := manager.loadOAuth()
	manager.ownedCapabilities, manager.ownedOAuth = capabilities, oauth
	// Only the site owner installs a fully decoded snapshot. A failed read
	// leaves the owner unavailable until its next bounded recovery attempt.
	var retryAfter time.Time
	reload := func() error {
		encodedCapabilities, encodedOAuth, err := manager.storage.Load()
		nextCapabilities := map[string]Capability{}
		nextOAuth := manager.loadOAuth()
		if err == nil && len(encodedCapabilities) > 0 {
			err = json.Unmarshal(encodedCapabilities, &nextCapabilities)
		}
		if err == nil && len(encodedOAuth) > 0 {
			err = json.Unmarshal(encodedOAuth, &nextOAuth)
		}
		if err == nil && (nextCapabilities == nil || nextOAuth == nil || nextOAuth.Clients == nil || nextOAuth.Refresh == nil) {
			err = errors.New("invalid AI storage snapshot")
		}
		if err == nil {
			capabilities, oauth = nextCapabilities, nextOAuth
			manager.ownedCapabilities, manager.ownedOAuth = capabilities, oauth
		} else {
			retryAfter = time.Now().Add(time.Second)
		}
		return err
	}
	if manager.storage != nil {
		manager.loadError = reload()
	}
	for {
		select {
		case <-manager.stop:
			return
		case now := <-clock.C:
			pruneSessions(sessions, sessionStops, now)
			prunePairings(pairings, now)
			oauth.prune(now)
		case request := <-manager.requests:
			if request.kind == "reload-storage" {
				for key := range sessions {
					stopSession(sessions, sessionStops, key)
				}
				clear(pairings)
			}
			// A failed revocation write must reach durable storage before a
			// reload may replace the owner's stricter in-memory decision.
			if oauth.pendingRevocation != nil && request.kind != "close" {
				if !time.Now().Before(retryAfter) {
					oauth.pendingRevocation = manager.persist()
					if oauth.pendingRevocation != nil {
						retryAfter = time.Now().Add(time.Second)
					}
				}
				if oauth.pendingRevocation != nil {
					request.respond(managerResponse{err: oauth.pendingRevocation})
					continue
				}
			}
			if request.kind == "reload-storage" {
				manager.loadError = reload()
				request.respond(managerResponse{err: manager.loadError})
				continue
			}
			if manager.loadError != nil && request.kind != "close" && !time.Now().Before(retryAfter) {
				manager.loadError = reload()
			}
			if manager.loadError != nil && request.kind != "close" {
				request.respond(managerResponse{err: manager.loadError})
				continue
			}
			pruneSessions(sessions, sessionStops, time.Now())
			// Temporary grants live only in this owner process and are never persisted.
			prunePairings(pairings, time.Now())
			if request.oauth != nil {
				request.respond(manager.handleOAuth(*request.oauth, oauth, capabilities, sessions, sessionStops, pairings))
				continue
			}
			if strings.HasPrefix(request.kind, "pairing-") {
				request.respond(manager.handlePairing(request, pairings, capabilities))
				continue
			}
			switch request.kind {
			case "close":
				request.respond(managerResponse{ok: true})
				close(manager.stop)
				return
			case "public-demo-session":
				key := "public-demo:" + request.domain
				session, found := sessions[key]
				if !found {
					token, err := randomToken()
					if err != nil {
						request.respond(managerResponse{err: err})
						continue
					}
					stop := make(chan struct{})
					now := time.Now().UTC()
					session = Session{Domain: request.domain, Owner: request.owner, CapabilityID: "demo:" + tokenHash(token), Scopes: StandardScopes(), Created: now, Expires: now.Add(request.duration), Done: stop}
					sessions[key], sessionStops[key] = session, stop
				}
				request.respond(managerResponse{session: session, ok: !found, capability: Capability{ID: session.CapabilityID, Domain: session.Domain, Owner: session.Owner, Scopes: append([]string(nil), session.Scopes...), Created: session.Created}})
			case "revoke-domain":
				previous := map[string]Capability{}
				for id, capability := range capabilities {
					if capability.Domain == request.domain {
						previous[id] = capability
						capability.Revoked = true
						capabilities[id] = capability
					}
				}
				if err := manager.saveCapabilities(capabilities); err != nil {
					for id, capability := range previous {
						capabilities[id] = capability
					}
					request.respond(managerResponse{err: err})
					continue
				}
				for key, session := range sessions {
					if session.Domain == request.domain {
						stopSession(sessions, sessionStops, key)
					}
				}
				for key, pairing := range pairings {
					if pairing.Domain == request.domain {
						delete(pairings, key)
					}
				}
				request.respond(managerResponse{ok: true})
			case "issue":
				token, err := randomToken()
				if err != nil {
					request.respond(managerResponse{err: err})
					continue
				}
				capability := Capability{ID: tokenHash(token), Domain: request.domain, Owner: request.owner, Scopes: append([]string(nil), request.scopes...), Created: time.Now().UTC(), PagePath: request.pagePath, Task: request.task}
				capabilities[capability.ID] = capability
				if err := manager.saveCapabilities(capabilities); err != nil {
					delete(capabilities, capability.ID)
					request.respond(managerResponse{err: err})
					continue
				}
				request.respond(managerResponse{capability: capability, session: Session{Token: token}})
			case "exchange":
				capability, found := capabilities[tokenHash(request.token)]
				if !found || capability.Revoked || capability.Domain != request.domain {
					request.respond(managerResponse{err: errors.New("capability is invalid")})
					continue
				}
				sessionToken, err := randomToken()
				if err != nil {
					request.respond(managerResponse{err: err})
					continue
				}
				stop := make(chan struct{})
				sessionStops[tokenHash(sessionToken)] = stop
				session := Session{Done: stop, Token: sessionToken, CapabilityID: capability.ID, Domain: capability.Domain, Owner: capability.Owner, Scopes: append([]string(nil), capability.Scopes...), Created: time.Now().UTC(), Expires: time.Now().UTC().Add(15 * time.Minute)}
				sessions[tokenHash(sessionToken)] = session
				request.respond(managerResponse{session: session})
			case "lookup":
				session, found := sessions[tokenHash(request.token)]
				if !found || time.Now().UTC().After(session.Expires) || session.Domain != request.domain {
					request.respond(managerResponse{err: errors.New("editor session is invalid")})
					continue
				}
				request.respond(managerResponse{session: session})
			case "list-capabilities":
				result := make([]Capability, 0, len(capabilities))
				for _, capability := range capabilities {
					if capability.Revoked || capability.Domain != request.domain || capability.Owner != request.owner {
						continue
					}
					capability.Scopes = append([]string(nil), capability.Scopes...)
					result = append(result, capability)
				}
				sort.Slice(result, func(left, right int) bool {
					if result[left].Created.Equal(result[right].Created) {
						return result[left].ID < result[right].ID
					}
					return result[left].Created.After(result[right].Created)
				})
				total := len(result)
				if request.limit > 0 {
					start, end := pageRange(total, request.offset, request.limit)
					result = result[start:end]
				}
				request.respond(managerResponse{capabilities: result, total: total})
			case "list":
				result := make([]SessionInfo, 0, len(sessions))
				now := time.Now().UTC()
				for sessionKey, session := range sessions {
					if session.Expires.Before(now) || session.Domain != request.domain || session.Owner != request.owner {
						if session.Expires.Before(now) {
							stopSession(sessions, sessionStops, sessionKey)
						}
						continue
					}
					result = append(result, SessionInfo{ID: sessionKey[:12], CapabilityID: session.CapabilityID, Domain: session.Domain, Owner: session.Owner, Scopes: append([]string(nil), session.Scopes...), Created: session.Created, Expires: session.Expires})
				}
				sort.Slice(result, func(left, right int) bool {
					if result[left].Created.Equal(result[right].Created) {
						return result[left].ID < result[right].ID
					}
					return result[left].Created.After(result[right].Created)
				})
				total := len(result)
				if request.limit > 0 {
					start, end := pageRange(total, request.offset, request.limit)
					result = result[start:end]
				}
				request.respond(managerResponse{sessions: result, total: total})
			case "revoke-session":
				_, session, found := findSession(sessions, request.sessionID)
				capability, capabilityFound := capabilities[session.CapabilityID]
				if !found || !capabilityFound || session.Domain != request.domain || session.Owner != request.owner ||
					capability.Domain != request.domain || capability.Owner != request.owner {
					request.respond(managerResponse{err: errors.New("editor session is invalid")})
					continue
				}

				// A session is minted from a persistent capability link. Revoking only
				// one bearer session would leave that link able to mint a replacement,
				// so the administrator action revokes the capability and all its sessions.
				previousRevoked := capability.Revoked
				capability.Revoked = true
				capabilities[capability.ID] = capability
				if err := manager.saveCapabilities(capabilities); err != nil {
					capability.Revoked = previousRevoked
					capabilities[capability.ID] = capability
					request.respond(managerResponse{err: err})
					continue
				}
				for sessionKey, activeSession := range sessions {
					if activeSession.CapabilityID == capability.ID {
						stopSession(sessions, sessionStops, sessionKey)
					}
				}
				request.respond(managerResponse{ok: true})
			case "extend-session":
				sessionKey, session, found := findSession(sessions, request.sessionID)
				if !found || session.Domain != request.domain || session.Owner != request.owner {
					request.respond(managerResponse{err: errors.New("editor session is invalid")})
					continue
				}
				if request.duration <= 0 || request.duration > 24*time.Hour {
					request.respond(managerResponse{err: errors.New("session extension is invalid")})
					continue
				}
				session.Expires = time.Now().UTC().Add(request.duration)
				sessions[sessionKey] = session
				request.respond(managerResponse{session: session})
			case "restrict-session":
				sessionKey, session, found := findSession(sessions, request.sessionID)
				capability, capabilityFound := capabilities[session.CapabilityID]
				if !found || !capabilityFound || session.Domain != request.domain || session.Owner != request.owner ||
					capability.Domain != request.domain || capability.Owner != request.owner ||
					!scopesAreSubset(request.newScopes, session.Scopes) || !scopesAreSubset(request.newScopes, capability.Scopes) {
					request.respond(managerResponse{err: errors.New("session restriction is invalid")})
					continue
				}

				// The capability token is reusable, so a session-only restriction is
				// not a security boundary. Persist the narrower capability first so
				// every future exchange inherits the administrator's restriction.
				previousScopes := append([]string(nil), capability.Scopes...)
				capability.Scopes = append([]string(nil), request.newScopes...)
				capabilities[capability.ID] = capability
				if err := manager.saveCapabilities(capabilities); err != nil {
					capability.Scopes = previousScopes
					capabilities[capability.ID] = capability
					request.respond(managerResponse{err: err})
					continue
				}

				for activeSessionKey, activeSession := range sessions {
					if activeSession.CapabilityID != capability.ID {
						continue
					}
					// Existing work loses its contact channel; subsequent requests see
					// the narrower permissions through a fresh session lifetime.
					close(sessionStops[activeSessionKey])
					stop := make(chan struct{})
					sessionStops[activeSessionKey] = stop
					activeSession.Done = stop
					activeSession.Scopes = intersectScopes(activeSession.Scopes, capability.Scopes)
					sessions[activeSessionKey] = activeSession
				}
				session = sessions[sessionKey]
				request.respond(managerResponse{session: session})
			case "validate-capability":
				capability, found := capabilities[tokenHash(request.token)]
				if !found || capability.Revoked || capability.Domain != request.domain {
					request.respond(managerResponse{err: errors.New("capability is invalid")})
					continue
				}
				request.respond(managerResponse{capability: capability})
			case "revoke":
				capability, found := capabilities[tokenHash(request.token)]
				if !found {
					request.respond(managerResponse{err: errors.New("capability is invalid")})
					continue
				}
				previousRevoked := capability.Revoked
				capability.Revoked = true
				capabilities[capability.ID] = capability
				if err := manager.saveCapabilities(capabilities); err != nil {
					capability.Revoked = previousRevoked
					capabilities[capability.ID] = capability
					request.respond(managerResponse{err: err})
					continue
				}
				for sessionKey, session := range sessions {
					if session.CapabilityID == capability.ID {
						stopSession(sessions, sessionStops, sessionKey)
					}
				}
				request.respond(managerResponse{ok: true})
			case "revoke-id":
				capability, found := capabilities[request.sessionID]
				if !found || capability.Domain != request.domain || capability.Owner != request.owner {
					request.respond(managerResponse{err: errors.New("capability is invalid")})
					continue
				}
				previousRevoked := capability.Revoked
				capability.Revoked = true
				capabilities[capability.ID] = capability
				if err := manager.saveCapabilities(capabilities); err != nil {
					capability.Revoked = previousRevoked
					capabilities[capability.ID] = capability
					request.respond(managerResponse{err: err})
					continue
				}
				for sessionKey, session := range sessions {
					if session.CapabilityID == capability.ID {
						stopSession(sessions, sessionStops, sessionKey)
					}
				}
				request.respond(managerResponse{ok: true})
			}
		}
	}
}

func (manager *Manager) saveCapabilities(capabilities map[string]Capability) error {
	return manager.persist()
}

func (manager *Manager) request(request managerRequest) managerResponse {
	if manager == nil {
		return managerResponse{err: errors.New("capability manager is unavailable")}
	}
	if manager.resolve != nil {
		return manager.routedRequest(request)
	}
	// Caller-owned input slices are borrowed only for this synchronous copy.
	request.scopes = append([]string(nil), request.scopes...)
	request.newScopes = append([]string(nil), request.newScopes...)
	if request.oauth != nil {
		oauth := *request.oauth
		oauth.client.RedirectURIs = append([]string(nil), oauth.client.RedirectURIs...)
		oauth.authorization.Scopes = append([]string(nil), oauth.authorization.Scopes...)
		request.oauth = &oauth
	}
	select {
	case manager.requests <- request:
		return <-request.reply
	case <-manager.stop:
		return managerResponse{err: errors.New("capability manager is stopped")}
	}
}

// PublicDemoSession is an explicitly public boundary grant, never an OAuth
// credential. The caller must verify the configured demo domain on every call.
func (manager *Manager) PublicDemoSession(domain, owner string, lifetime time.Duration) (Session, Capability, bool, error) {
	response := manager.request(managerRequest{kind: "public-demo-session", domain: normalizeDomain(domain), owner: owner, duration: lifetime, reply: make(chan managerResponse, 1)})
	return response.session, response.capability, response.ok, response.err
}

func (manager *Manager) RevokeDomain(domain string) error {
	return manager.request(managerRequest{kind: "revoke-domain", domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)}).err
}

func (manager *Manager) Issue(domain string, scopes []string) (string, Capability, error) {
	return manager.IssueFor(domain, "", scopes)
}

func (manager *Manager) IssueFor(domain, owner string, scopes []string) (string, Capability, error) {
	return manager.IssueForTask(domain, owner, scopes, "", "")
}

func (manager *Manager) IssueForTask(domain, owner string, scopes []string, pagePath, task string) (string, Capability, error) {
	response := manager.request(managerRequest{kind: "issue", domain: normalizeDomain(domain), owner: strings.ToLower(strings.TrimSpace(owner)), scopes: scopes, pagePath: strings.TrimSpace(pagePath), task: strings.TrimSpace(task), reply: make(chan managerResponse, 1)})
	return response.session.Token, response.capability, response.err
}

func (manager *Manager) Exchange(token, domain string) (Session, error) {
	response := manager.request(managerRequest{kind: "exchange", token: token, domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.session, response.err
}

func (manager *Manager) ValidateCapability(token, domain string) (Capability, error) {
	response := manager.request(managerRequest{kind: "validate-capability", token: token, domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.capability, response.err
}

func (manager *Manager) Lookup(sessionToken, domain string) (Session, error) {
	response := manager.request(managerRequest{kind: "lookup", token: sessionToken, domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.session, response.err
}

// ValidateSession binds the short-lived session to the capability URL that was used to create it.
// This prevents a valid session from one capability link being replayed through another link.
func (manager *Manager) ValidateSession(sessionToken, capabilityToken, domain string) (Session, error) {
	session, err := manager.Lookup(sessionToken, domain)
	if err != nil {
		return Session{}, err
	}
	if capabilityToken == "" || session.CapabilityID != tokenHash(capabilityToken) {
		return Session{}, errors.New("editor session is not bound to capability")
	}
	return session, nil
}

func (manager *Manager) Revoke(token string) error {
	response := manager.request(managerRequest{kind: "revoke", token: token, reply: make(chan managerResponse, 1)})
	return response.err
}

func (manager *Manager) ListCapabilities(owner, domain string) ([]Capability, error) {
	response := manager.request(managerRequest{kind: "list-capabilities", owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.capabilities, response.err
}

func (manager *Manager) List(owner, domain string) ([]SessionInfo, error) {
	response := manager.request(managerRequest{kind: "list", owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.sessions, response.err
}

func (manager *Manager) RevokeSession(sessionToken, owner, domain string) error {
	response := manager.request(managerRequest{kind: "revoke-session", sessionID: sessionToken, owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.err
}

func (manager *Manager) ExtendSession(sessionToken, owner, domain string, duration time.Duration) error {
	response := manager.request(managerRequest{kind: "extend-session", sessionID: sessionToken, owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), duration: duration, reply: make(chan managerResponse, 1)})
	return response.err
}

func (manager *Manager) RestrictSession(sessionToken, owner, domain string, scopes []string) error {
	response := manager.request(managerRequest{kind: "restrict-session", sessionID: sessionToken, owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), newScopes: scopes, reply: make(chan managerResponse, 1)})
	return response.err
}

func (manager *Manager) RevokeCapabilityID(capabilityID, owner, domain string) error {
	response := manager.request(managerRequest{kind: "revoke-id", sessionID: strings.TrimSpace(capabilityID), owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), reply: make(chan managerResponse, 1)})
	return response.err
}

func (manager *Manager) Close() {
	if manager != nil && manager.resolve != nil {
		return
	}
	if manager == nil {
		return
	}
	reply := make(chan managerResponse, 1)
	select {
	case manager.requests <- managerRequest{kind: "close", reply: reply}:
		<-reply
	case <-manager.stop:
	}
	<-manager.done
}

func ManifestJSON(manifest Manifest) ([]byte, error) { return json.Marshal(manifest) }

func ManifestResponse(response http.ResponseWriter, request *http.Request, manifest Manifest) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	response.Header().Set("Referrer-Policy", "no-referrer")
	if strings.Contains(request.Header.Get("Accept"), "text/plain") {
		response.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = response.Write([]byte(manifest.Instructions))
		return
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(response).Encode(manifest)
}

func tokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}
func randomToken() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}
func normalizeDomain(domain string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
}

func intersectScopes(current, allowed []string) []string {
	result := make([]string, 0, len(current))
	for _, currentScope := range current {
		for _, allowedScope := range allowed {
			if currentScope == allowedScope {
				result = append(result, currentScope)
				break
			}
		}
	}
	return result
}

func scopesAreSubset(candidate, current []string) bool {
	for _, requestedScope := range candidate {
		found := false
		for _, currentScope := range current {
			if requestedScope == currentScope {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func findSession(sessions map[string]Session, sessionID string) (string, Session, bool) {
	trimmedID := strings.TrimSpace(sessionID)
	if trimmedID == "" {
		return "", Session{}, false
	}
	var foundKey string
	var foundSession Session
	for sessionKey, session := range sessions {
		if !strings.HasPrefix(sessionKey, trimmedID) {
			continue
		}
		if foundKey != "" {
			return "", Session{}, false
		}
		foundKey = sessionKey
		foundSession = session
	}
	return foundKey, foundSession, foundKey != ""
}

// Pagination stays with the process that owns capability and session records.
func pageRange(total, offset, limit int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		offset = 0
		if total > 0 {
			offset = ((total - 1) / limit) * limit
		}
	}
	end := total
	if limit < total-offset {
		end = offset + limit
	}
	return offset, end
}

func (manager *Manager) ListCapabilitiesPage(owner, domain string, offset, limit int) ([]Capability, int, error) {
	response := manager.request(managerRequest{kind: "list-capabilities", owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), offset: offset, limit: limit, reply: make(chan managerResponse, 1)})
	return response.capabilities, response.total, response.err
}

func (manager *Manager) ListSessionsPage(owner, domain string, offset, limit int) ([]SessionInfo, int, error) {
	response := manager.request(managerRequest{kind: "list", owner: strings.ToLower(strings.TrimSpace(owner)), domain: normalizeDomain(domain), offset: offset, limit: limit, reply: make(chan managerResponse, 1)})
	return response.sessions, response.total, response.err
}

// Only the manager owner closes session lifetimes. Consumers receive the
// channel so revocation, expiry and shutdown also cancel work already in flight.
func stopSession(sessions map[string]Session, stops map[string]chan struct{}, key string) {
	if stop, found := stops[key]; found {
		close(stop)
		delete(stops, key)
	}
	delete(sessions, key)
}

func pruneSessions(sessions map[string]Session, stops map[string]chan struct{}, now time.Time) {
	for key, session := range sessions {
		if !now.Before(session.Expires) {
			stopSession(sessions, stops, key)
		}
	}
}
