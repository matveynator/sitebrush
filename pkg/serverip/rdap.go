package serverip

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type NetworkOwner struct {
	Name    string `json:"name,omitempty"`
	Support string `json:"support,omitempty"`
}

// LookupNetworkOwner submits only the server's public source IP to registry
// services. Contact links are verified provider pages, not registry prose.
func LookupNetworkOwner(stop <-chan struct{}, address netip.Addr) NetworkOwner {
	if !address.IsGlobalUnicast() || address.IsPrivate() {
		return NetworkOwner{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	owner := lookupRDAPNetwork(ctx, client, address)
	if owner == "" {
		owner = lookupASHolder(ctx, client, address)
	}
	if strings.Contains(strings.ToLower(owner), "hetzner") {
		return NetworkOwner{Name: "Hetzner Online GmbH", Support: "https://www.hetzner.com/support/contact/"}
	}
	return NetworkOwner{Name: owner}
}

func lookupRDAPNetwork(ctx context.Context, client *http.Client, address netip.Addr) string {
	registry := "ipv6"
	if address.Is4() {
		registry = "ipv4"
	}
	var bootstrap struct{ Services [][2][]string }
	lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := readRegistryJSON(lookup, client, "https://data.iana.org/rdap/"+registry+".json", &bootstrap); err != nil {
		return ""
	}
	registryURL, specificity := "", -1
	for _, service := range bootstrap.Services {
		if len(service[1]) == 0 {
			continue
		}
		for _, rawPrefix := range service[0] {
			prefix, err := netip.ParsePrefix(rawPrefix)
			if err == nil && prefix.Bits() > specificity && prefix.Contains(address) {
				registryURL, specificity = service[1][0], prefix.Bits()
			}
		}
	}
	// Bootstrap data selects a registry. URLs, paths and redirect policy are
	// controlled by the application before contacting any registry.
	var endpoint string
	switch strings.TrimRight(registryURL, "/") {
	case "https://rdap.arin.net/registry":
		endpoint = "https://rdap.arin.net/registry/ip/"
	case "https://rdap.db.ripe.net":
		endpoint = "https://rdap.db.ripe.net/ip/"
	case "https://rdap.apnic.net":
		endpoint = "https://rdap.apnic.net/ip/"
	case "https://rdap.lacnic.net/rdap":
		endpoint = "https://rdap.lacnic.net/rdap/ip/"
	case "https://rdap.afrinic.net/rdap":
		endpoint = "https://rdap.afrinic.net/rdap/ip/"
	default:
		return ""
	}
	var network struct {
		Entities []struct {
			Roles []string
			Card  []json.RawMessage `json:"vcardArray"`
		}
	}
	if err := readRegistryJSON(lookup, client, endpoint+address.String(), &network); err != nil {
		return ""
	}
	for _, entity := range network.Entities {
		for _, role := range entity.Roles {
			if role != "registrant" || len(entity.Card) != 2 {
				continue
			}
			var fields [][]json.RawMessage
			if json.Unmarshal(entity.Card[1], &fields) != nil {
				continue
			}
			for _, field := range fields {
				var kind, organization string
				if len(field) == 4 && json.Unmarshal(field[0], &kind) == nil && kind == "org" &&
					json.Unmarshal(field[3], &organization) == nil {
					if label := registryName(organization); label != "" {
						return label
					}
				}
			}
		}
	}
	return ""
}

func lookupASHolder(ctx context.Context, client *http.Client, address netip.Addr) string {
	var network struct {
		Data struct{ ASNs []json.RawMessage }
	}
	if readRegistryJSON(ctx, client, "https://stat.ripe.net/data/network-info/data.json?resource="+url.QueryEscape(address.String()), &network) != nil ||
		len(network.Data.ASNs) != 1 {
		return ""
	}
	asn, err := strconv.ParseUint(strings.Trim(string(network.Data.ASNs[0]), `"`), 10, 32)
	if err != nil || asn == 0 {
		return ""
	}
	var autonomousSystem struct {
		Data struct{ Holder string }
	}
	if readRegistryJSON(ctx, client, "https://stat.ripe.net/data/as-overview/data.json?resource=AS"+strconv.FormatUint(asn, 10), &autonomousSystem) != nil {
		return ""
	}
	return registryName(autonomousSystem.Data.Holder)
}

func registryName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	runes := []rune(name)
	return string(runes[:min(len(runes), 120)])
}

func readRegistryJSON(ctx context.Context, client *http.Client, endpoint string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New("network registration data unavailable")
	}
	return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(target)
}
