package mailout

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

type EgressEndpoint struct {
	Domain  string `json:"domain"`
	Host    string `json:"host,omitempty"`
	Port    string `json:"port"`
	Reached bool   `json:"reached"`
	Failure string `json:"failure,omitempty"`
}

type EgressReport struct {
	Source     string           `json:"source"`
	CheckedAt  time.Time        `json:"checkedAt"`
	State      string           `json:"state"`
	MX         []EgressEndpoint `json:"mx"`
	Internet   EgressEndpoint   `json:"internet"`
	Submission []EgressEndpoint `json:"submission,omitempty"`
	Attempted  int              `json:"attempted"`
	Reachable  int              `json:"reachable"`
}

// ProbeEgress opens only TCP connections to fixed public MX destinations and
// the configured relay. Socket and DNS deadlines are transport boundaries.
func ProbeEgress(stop <-chan struct{}, source netip.Addr, submission Submission) EgressReport {
	source = source.Unmap()
	report := EgressReport{Source: source.String(), State: "inconclusive"}
	if !publicProbeAddress(source) {
		report.Source, report.State = "", "source_unavailable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	domains := [...]string{
		"gmail.com", "outlook.com", "yahoo.com", "icloud.com", "proton.me",
		"fastmail.com", "zohomail.com", "gmx.com", "yandex.ru", "mail.ru",
	}
	if report.Source != "" {
		report.MX = make([]EgressEndpoint, len(domains))
		for first := 0; first < len(domains); first += 3 {
			batch := domains[first:min(first+3, len(domains))]
			type observation struct {
				index int
				probe EgressEndpoint
			}
			results := make(chan observation, len(batch))
			for offset, domain := range batch {
				go func(index int, domain string) {
					results <- observation{index, probeMX(ctx, source, domain)}
				}(first+offset, domain)
			}
			for range batch {
				result := <-results
				report.MX[result.index] = result.probe
			}
		}
		report.Internet = probePublicTCP(ctx, source, "data.iana.org", "443")
	}
	if submission.Address() != "" {
		host, _, _ := net.SplitHostPort(submission.Address())
		// A submission relay is a separate, administrator-configured route.
		for _, port := range [...]string{"587", "465"} {
			result := EgressEndpoint{Domain: host, Host: host, Port: port}
			probe, stopProbe := context.WithTimeout(ctx, 3*time.Second)
			dialer := net.Dialer{}
			connection, err := dialer.DialContext(probe, "tcp", net.JoinHostPort(host, port))
			if err == nil {
				_ = connection.Close()
				result.Reached = true
			} else {
				result.Failure = ConnectionFailure(err)
			}
			stopProbe()
			report.Submission = append(report.Submission, result)
		}
	}
	independent := make(map[string]bool, len(domains))
	sourceUnavailable := false
	for _, result := range report.MX {
		if result.Reached {
			report.Reachable++
		}
		if result.Host != "" && result.Failure != "Mail server DNS lookup failed" && result.Failure != "No public address for the source IP family" {
			report.Attempted++
		}
		if result.Failure == "SMTP source address unavailable" {
			sourceUnavailable = true
		}
		if result.Reached || result.Failure == "Connection timed out" || result.Failure == "SMTP connection refused" {
			operator, err := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(result.Host))
			if err == nil {
				independent[operator] = true
			}
		}
	}
	switch {
	case report.Reachable != 0:
		report.State = "reachable"
	case sourceUnavailable:
		report.State = "source_unavailable"
	case report.Internet.Reached && len(independent) >= 5:
		report.State = "likely_blocked"
	}
	report.CheckedAt = time.Now().UTC()
	return report
}

func probeMX(ctx context.Context, source netip.Addr, domain string) EgressEndpoint {
	deadline, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	mx, err := net.DefaultResolver.LookupMX(deadline, domain+".")
	if err != nil {
		return EgressEndpoint{Domain: domain, Port: "25", Failure: "Mail server DNS lookup failed"}
	}
	slices.SortStableFunc(mx, func(first, second *net.MX) int { return int(first.Pref) - int(second.Pref) })
	result := EgressEndpoint{Domain: domain, Port: "25", Failure: "No mail exchanger"}
	for _, record := range mx {
		if deadline.Err() != nil {
			break
		}
		if host := strings.TrimSuffix(record.Host, "."); host != "" {
			observation := probePublicTCP(deadline, source, host, "25")
			observation.Domain = domain
			if observation.Reached {
				return observation
			}
			if result.Host == "" || observation.Failure == "SMTP source address unavailable" ||
				result.Failure == "Mail server DNS lookup failed" || result.Failure == "No public address for the source IP family" {
				result = observation
			}
		}
	}
	return result
}

func probePublicTCP(ctx context.Context, source netip.Addr, host, port string) EgressEndpoint {
	result := EgressEndpoint{Domain: host, Host: host, Port: port}
	deadline, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	lookupNetwork, dialNetwork := "ip6", "tcp6"
	if source.Is4() {
		lookupNetwork, dialNetwork = "ip4", "tcp4"
	}
	addresses, err := net.DefaultResolver.LookupNetIP(deadline, lookupNetwork, host+".")
	if err != nil {
		result.Failure = "Mail server DNS lookup failed"
		return result
	}
	for _, address := range addresses {
		if !publicProbeAddress(address.Unmap()) {
			continue
		}
		dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: source.AsSlice()}}
		attempt, stopAttempt := context.WithTimeout(deadline, time.Second)
		connection, err := dialer.DialContext(attempt, dialNetwork, net.JoinHostPort(address.String(), port))
		stopAttempt()
		if err != nil {
			result.Failure = ConnectionFailure(err)
		} else {
			_ = connection.Close()
			result.Reached = true
		}
		if result.Reached || result.Failure == "SMTP source address unavailable" || deadline.Err() != nil {
			return result
		}
	}
	if result.Failure == "" {
		result.Failure = "No public address for the source IP family"
	}
	return result
}

func publicProbeAddress(address netip.Addr) bool {
	if !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	for _, prefix := range [...]string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001:db8::/32"} {
		if netip.MustParsePrefix(prefix).Contains(address) {
			return false
		}
	}
	return true
}
