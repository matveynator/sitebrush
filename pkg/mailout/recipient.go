package mailout

import (
	"context"
	"errors"
	"net"
	"slices"
	"sort"
	"strings"

	"golang.org/x/net/idna"
)

type RecipientResolver interface {
	LookupMX(context.Context, string) ([]*net.MX, error)
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

type RecipientRouteError struct {
	Reason string
}

func (err RecipientRouteError) Error() string { return err.Reason }

const (
	RecipientDomainInvalid     = "Recipient domain is invalid or reserved"
	RecipientNoMail            = "Recipient domain explicitly does not accept mail"
	RecipientNoRoute           = "Recipient domain has no mail route"
	RecipientDNSUnavailable    = "Recipient DNS lookup temporarily unavailable"
	RecipientConnectionRefused = "Recipient SMTP server refused the connection"
)

// ValidateRecipient checks whether an address is eligible for delivery without consulting DNS.
func ValidateRecipient(recipient string) error {
	address, err := parseSingleAddress(recipient)
	if err != nil {
		return invalidRecipient()
	}
	_, err = validateRecipientDomain(addressDomain(address))
	return err
}

func invalidRecipient() error {
	return PermanentError{Err: RecipientRouteError{Reason: RecipientDomainInvalid}}
}

func validateRecipientDomain(domain string) (string, error) {
	domain, err := idna.Lookup.ToASCII(domain)
	domain = strings.TrimSuffix(strings.ToLower(domain), ".")
	if err != nil || !strings.Contains(domain, ".") || net.ParseIP(domain) != nil {
		return "", invalidRecipient()
	}
	for _, reserved := range [...]string{"example", "example.com", "example.net", "example.org", "invalid", "test", "localhost"} {
		if domain == reserved || strings.HasSuffix(domain, "."+reserved) {
			return "", invalidRecipient()
		}
	}
	return domain, nil
}

func ResolveRecipient(ctx context.Context, resolver RecipientResolver, recipient string) ([]string, error) {
	address, err := parseSingleAddress(recipient)
	if err != nil {
		return nil, invalidRecipient()
	}
	return resolveRecipientDomain(ctx, resolver, addressDomain(address))
}

func resolveRecipientDomain(ctx context.Context, resolver RecipientResolver, domain string) ([]string, error) {
	domain, err := validateRecipientDomain(domain)
	if err != nil {
		return nil, err
	}
	fail := func(reason string) ([]string, error) {
		return nil, PermanentError{Err: RecipientRouteError{Reason: reason}}
	}
	temporary := RecipientRouteError{Reason: RecipientDNSUnavailable}
	mx, err := resolver.LookupMX(ctx, domain+".")
	if err != nil && !dnsNotFound(err) {
		return nil, temporary
	}
	if len(mx) == 1 && mx[0].Pref == 0 && mx[0].Host == "." {
		return fail(RecipientNoMail)
	}
	if len(mx) == 0 {
		addresses, err := resolver.LookupIPAddr(ctx, domain+".")
		if err != nil && !dnsNotFound(err) {
			return nil, temporary
		}
		if len(addresses) == 0 {
			return fail(RecipientNoRoute)
		}
		return []string{domain}, nil
	}
	mx = slices.Clone(mx)
	sort.SliceStable(mx, func(first, second int) bool { return mx[first].Pref < mx[second].Pref })
	hosts := make([]string, 0, len(mx))
	confirmed := false
	for _, record := range mx {
		host := strings.TrimSuffix(record.Host, ".")
		if host == "" {
			continue
		}
		addresses, err := resolver.LookupIPAddr(ctx, host+".")
		if len(addresses) > 0 {
			confirmed = true
			hosts = append(hosts, host)
		} else if err != nil && !dnsNotFound(err) {
			// A temporary lookup failure may still leave another MX usable.
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		return fail(RecipientNoRoute)
	}
	if !confirmed {
		return nil, temporary
	}
	return hosts, nil
}

func dnsNotFound(err error) bool {
	var dnsError *net.DNSError
	return errors.As(err, &dnsError) && dnsError.IsNotFound
}
