package mailout

import (
	"context"
	"errors"
	"net"
	"reflect"
	"syscall"
	"testing"
)

type recipientFixture struct {
	mx        []*net.MX
	addresses []net.IPAddr
	mxError   error
}

func (fixture recipientFixture) LookupMX(context.Context, string) ([]*net.MX, error) {
	return fixture.mx, fixture.mxError
}

func (fixture recipientFixture) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return fixture.addresses, nil
}

func TestResolveRecipientMailRoutes(t *testing.T) {
	implicit := []net.IPAddr{{IP: net.ParseIP("192.0.2.10")}}
	for _, scenario := range []struct {
		name, recipient, reason string
		resolver                recipientFixture
		hosts                   []string
		permanent               bool
	}{
		{name: "implicit MX", recipient: "recipient@example.org", resolver: recipientFixture{addresses: implicit}, hosts: []string{"example.org"}},
		{name: "priority zero", recipient: "recipient@example.org", resolver: recipientFixture{mx: []*net.MX{{Host: "mx.example.org.", Pref: 0}}, addresses: implicit}, hosts: []string{"mx.example.org"}},
		{name: "null MX", recipient: "recipient@example.org", resolver: recipientFixture{mx: []*net.MX{{Host: "."}}, addresses: implicit}, reason: RecipientNoMail, permanent: true},
		{name: "no route", recipient: "recipient@example.org", resolver: recipientFixture{mxError: &net.DNSError{IsNotFound: true}}, reason: RecipientNoRoute, permanent: true},
		{name: "reserved", recipient: "recipient@sitebrush.example", reason: RecipientDomainInvalid, permanent: true},
		{name: "DNS timeout", recipient: "recipient@example.org", resolver: recipientFixture{mxError: context.DeadlineExceeded}, reason: RecipientDNSUnavailable},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			hosts, err := ResolveRecipient(context.Background(), scenario.resolver, scenario.recipient)
			var diagnosis RecipientRouteError
			if !reflect.DeepEqual(hosts, scenario.hosts) || IsPermanentFailure(err) != scenario.permanent ||
				(scenario.reason == "" && err != nil) || (scenario.reason != "" && (!errors.As(err, &diagnosis) || diagnosis.Reason != scenario.reason)) {
				t.Fatalf("hosts=%v error=%v", hosts, err)
			}
		})
	}
}

func TestRecipientSMTPRefusalIsPermanentOnlyAfterAllHostsRefuse(t *testing.T) {
	sender := DirectSender{lookupHosts: func(context.Context, string) ([]string, error) {
		return []string{"first.example.org", "second.example.org"}, nil
	}}
	for _, firstFailure := range []error{syscall.ECONNREFUSED, context.DeadlineExceeded} {
		dialed := 0
		sender.dialContext = func(context.Context, string, string) (net.Conn, error) {
			dialed++
			if dialed == 1 {
				return nil, firstFailure
			}
			return nil, syscall.ECONNREFUSED
		}
		err := sender.Send(context.Background(), Message{From: "sitebrush@example.net", To: "recipient@example.org"})
		if dialed != 2 || IsPermanentFailure(err) != errors.Is(firstFailure, syscall.ECONNREFUSED) {
			t.Fatalf("first failure=%v attempts=%d outcome=%v", firstFailure, dialed, err)
		}
	}
}
