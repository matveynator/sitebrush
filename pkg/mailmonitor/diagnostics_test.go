package mailmonitor

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDiagnosticBoundsAndSMTPOutcome(t *testing.T) {
	for _, diagnostic := range []Diagnostic{
		{Transport: "netchan(quic:9876)", ClientIP: "192.0.2.1", SMTPServer: "mx.example:25", SMTPCode: "250", SMTPReply: "OK", Failure: "stale failure", Identifiers: "trace"},
		{Transport: strings.Repeat("q", 100), ClientIP: strings.Repeat("a", 80), SMTPServer: strings.Repeat("x", 300), SMTPCode: "550long", SMTPReply: strings.Repeat("y", 100), Identifiers: strings.Repeat("z", 1000)},
		{SMTPServer: strings.Repeat("世", 100), Failure: strings.Repeat("error", 30), Identifiers: strings.Repeat("trace", 200)},
	} {
		encoded := diagnostic.String()
		if len(encoded) > 500 {
			t.Fatalf("oversized diagnostic: %d", len(encoded))
		}
		var decoded Diagnostic
		if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.SMTPReply != "" && decoded.Failure != "" {
			t.Fatal("accepted reply retained stale failure", decoded)
		}
		if decoded != (Event{Detail: encoded}).Diagnostic() {
			t.Fatal("structured diagnostic did not round trip")
		}
	}
}

func TestHistoricalDiagnosticAndDisplayedDeliveryBoundary(t *testing.T) {
	for _, scenario := range []struct {
		event                     Event
		transport, failure, stage string
	}{
		{Event{Stage: "queued", Detail: "transport=netchan(quic:9876) source=192.0.2.1:5000"}, "netchan(quic:9876)", "", "queued"},
		{Event{Stage: "transport_sent", Detail: "transport=https"}, "https", "", "sent"},
		{Event{Stage: "accepted", AcceptedBy: "central_relay"}, "", "", "sent"},
		{Event{Stage: "accepted", AcceptedBy: "recipient_smtp"}, "", "", "accepted"},
		{Event{Stage: "failed", SMTPCode: "550", Detail: "untrusted peer prose"}, "", "Delivery failed", "rejected"},
		{Event{Stage: "retry", SMTPCode: "451", Detail: "untrusted peer prose"}, "", "Delivery failed", "temporary_failure"},
		{Event{Stage: "recovery_mail_failed", Detail: "connection unavailable"}, "", "Delivery failed", "recovery_mail_failed"},
		{Event{Stage: "queued", Detail: "transport=smtp"}, "", "", "queued"},
	} {
		diagnostic := scenario.event.Diagnostic()
		if diagnostic.Transport != scenario.transport || diagnostic.Failure != scenario.failure || scenario.event.DisplayStage() != scenario.stage {
			t.Fatalf("wrong diagnostic: %+v %+v", scenario, diagnostic)
		}
		if scenario.event.Detail == "transport=smtp" && diagnostic.Identifiers != scenario.event.Detail {
			t.Fatal("legacy identifiers lost")
		}
	}
}

func TestDeliveryViewKeepsEnvelopeAndRedactsPeerText(t *testing.T) {
	operation := Operation{Steps: []Event{
		{
			Kind: "email_confirm", MessageID: "message", Route: "local", Stage: "failed",
			SMTPCode: "550", Detail: (Diagnostic{
				Sender: "Sender <sitebrush@example.com>", SMTPServer: "mx.example.com:25",
				SMTPStage: "acceptance", SMTPReply: "peer echoed private confirmation code 123456",
			}).String(),
			Transport: "transport=smtp mx=mx.example.com source=192.0.2.1:41200 protocol=starttls code=123456",
		},
	}}
	operation.PrepareDeliveryView()
	step := operation.Steps[0]
	diagnostic := step.Diagnostic()
	if operation.Sender != "sitebrush@example.com" || operation.MessageKind != "email_confirm" ||
		diagnostic.SMTPStage != "acceptance" || diagnostic.Failure != "Message rejected" || diagnostic.SMTPServer != "mx.example.com:25" ||
		!strings.Contains(step.Transport, "source=192.0.2.1:41200") || strings.Contains(step.Transport+step.Detail, "123456") {
		t.Fatalf("unexpected delivery view: %+v %+v", operation, diagnostic)
	}
}

func TestTransportKeepsNetChanPseudoVersionAndRedactsSecrets(t *testing.T) {
	version := "v2.1.1-0.20261202221316-f61c85fc5805"
	transport := "transport=netchan netchan_sender=" + version + " netchan_receiver=" + version
	withSecrets := transport + " token = netchan_sender=" + version + " code=123456 netchan_sender=private-token-placeholder-012345"
	want := transport + " [redacted] [redacted] netchan_sender=[redacted]"
	if got := SafeTransport(withSecrets); got != want {
		t.Fatalf("transport = %q, want %q", got, want)
	}
	if strings.Contains(SafeError(errors.New(transport)), version) {
		t.Fatal("free-form errors retained the pseudo-version")
	}
}
