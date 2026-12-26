package mailmonitor

import (
	"net"
	"strconv"
	"strings"

	"github.com/matveynator/sitebrush/v2/pkg/mailout"
)

// Produce the same bounded delivery details for the initial page and its live
// updates. Older events may contain free text from an SMTP peer or a relay.
func (operation *Operation) PrepareDeliveryView() {
	var senderStep, kindStep, retryStep Event
	operation.RetryMessageID = ""
	for index := range operation.Steps {
		step := &operation.Steps[index]
		if operation.Stage == "retry" && step.Stage == "retry" && step.MessageID != "" && deliveryStepPreferred(*step, retryStep) {
			operation.RetryMessageID, retryStep = step.MessageID, *step
		}
		diagnostic := step.Diagnostic()
		sender := JournalMailbox(diagnostic.Sender)
		if sender != "" && deliveryStepPreferred(*step, senderStep) {
			operation.Sender, senderStep = sender, *step
		}
		if step.MessageID != "" && step.Kind != "" && deliveryStepPreferred(*step, kindStep) {
			operation.MessageKind, kindStep = step.Kind, *step
		}
		step.SMTPCode = journalSMTPCode(firstJournalField(diagnostic.SMTPCode, step.SMTPCode))
		step.Transport = journalTransport(firstJournalField(step.Transport, diagnostic.Identifiers, step.Detail))
		clean := Diagnostic{Sender: sender, SMTPServer: journalEndpoint(diagnostic.SMTPServer), SMTPCode: step.SMTPCode}
		switch diagnostic.SMTPStage {
		case "connect", "greeting", "starttls", "auth", "mail_from", "rcpt_to", "data", "acceptance":
			clean.SMTPStage = diagnostic.SMTPStage
		}
		clean.SMTPReply, clean.Failure = journalDeliveryReason(*step, diagnostic)
		step.Detail = clean.String()
		step.Metadata = nil
	}
	if operation.Stage == "retry" && operation.RetryMessageID == "" {
		operation.RetryMessageID = operation.MessageID
	}
}

func deliveryStepPreferred(candidate, previous Event) bool {
	if previous.CreatedAt == "" {
		return true
	}
	candidateSMTP := candidate.Route == mailout.RouteLocal || candidate.Route == mailout.RouteSubmission
	previousSMTP := previous.Route == mailout.RouteLocal || previous.Route == mailout.RouteSubmission
	if candidateSMTP != previousSMTP {
		return candidateSMTP
	}
	return candidate.CreatedAt >= previous.CreatedAt
}

func firstJournalField(fields ...string) string {
	for _, field := range fields {
		if field != "" {
			return field
		}
	}
	return ""
}

func journalDeliveryReason(step Event, diagnostic Diagnostic) (string, string) {
	switch diagnostic.SMTPReply {
	case "OK", "User unknown", "Mailbox full", "Relay denied", "Try again later", "Authentication failed",
		"Message accepted", "Temporary SMTP failure", "Message rejected", "SMTP response",
		"5.1.1 · User unknown", "4.2.2 · Mailbox full", "5.2.2 · Mailbox full",
		"5.7.1 · Delivery not authorized", "5.7.1 · Reverse DNS or IPv6 authentication",
		"5.7.1 · Source IP disallowed for direct sending", "5.7.1 · Sender reputation",
		"4.7.23 · Reverse DNS does not match", "5.7.25 · Reverse DNS does not match",
		"4.7.24 · SPF record needs review", "4.7.27 · SPF validation failed", "5.7.27 · SPF validation failed",
		"4.7.26 · Sender unauthenticated", "5.7.26 · Sender unauthenticated":
		return diagnostic.SMTPReply, ""
	}
	switch diagnostic.Failure {
	case mailout.RecipientDomainInvalid, mailout.RecipientNoMail, mailout.RecipientNoRoute,
		mailout.RecipientDNSUnavailable, mailout.RecipientConnectionRefused,
		"Delivery timed out", "Delivery canceled", "Mail server DNS lookup failed",
		"Connection timed out", "Mail server connection failed", "SMTP connection failed",
		"SMTP connection refused", "SMTP network unreachable", "SMTP source address unavailable",
		"SMTP relay does not offer STARTTLS", "SMTP relay authentication failed",
		mailout.ExpiredCode, mailout.ExpiredDelivery, mailout.AcceptanceUnknown,
		"SMTP greeting failed", "SMTP TLS negotiation failed", "SMTP sender rejected",
		"SMTP recipient rejected", "SMTP DATA failed", "registration-mail-abuse",
		"SMTP source is not authorized by SPF", "SMTP source is missing matching reverse DNS",
		"Mail relay rate limit reached", "Mail relay refused authorization", "Mail relay unavailable", "Mail relay rejected the request":
		return "", diagnostic.Failure
	}
	switch {
	case strings.HasPrefix(step.SMTPCode, "5"):
		return "", "Message rejected"
	case strings.HasPrefix(step.SMTPCode, "4"):
		return "", "Temporary SMTP failure"
	case step.Stage == "failed", step.Stage == "retry", strings.HasSuffix(step.Stage, "_failed"):
		return "", "Delivery failed"
	}
	return "", ""
}

func journalSMTPCode(raw string) string {
	code, err := strconv.Atoi(raw)
	if err != nil || len(raw) != 3 || code < 200 || code > 599 {
		return ""
	}
	return raw
}

func journalTransport(raw string) string {
	var segments []string
	for _, segment := range strings.Split(raw, "; ") {
		var protocol string
		var fields []string
		for _, field := range strings.Fields(segment) {
			name, entry, found := strings.Cut(field, "=")
			if !found {
				continue
			}
			switch name {
			case "transport":
				switch {
				case entry == "smtp", entry == "https", entry == "http", entry == "netchan", strings.HasPrefix(entry, "netchan("):
					protocol = entry
					if strings.HasPrefix(protocol, "netchan(") {
						protocol = "netchan"
					}
				}
			case "mx", "destination", "source", "host":
				if address := journalEndpoint(entry); address != "" {
					fields = append(fields, name+"="+address)
				}
			case "protocol", "network":
				switch entry {
				case "starttls", "plaintext", "quic", "tcp", "tcp+tls", "udp", "https", "http/1.1", "h2", "tls":
					fields = append(fields, name+"="+entry)
				}
			}
		}
		if protocol != "" {
			segments = append(segments, strings.Join(append([]string{"transport=" + protocol}, fields...), " "))
		}
	}
	return strings.Join(segments, "; ")
}

func journalEndpoint(raw string) string {
	if host, port, err := net.SplitHostPort(raw); err == nil {
		number, parseErr := strconv.Atoi(port)
		if parseErr != nil || number < 1 || number > 65535 || journalHost(host) == "" {
			return ""
		}
		return net.JoinHostPort(host, strconv.Itoa(number))
	}
	return journalHost(raw)
}

func journalHost(host string) string {
	if host == "localhost" || net.ParseIP(host) != nil {
		return host
	}
	if len(host) == 0 || len(host) > 253 || !strings.Contains(host, ".") {
		return ""
	}
	for _, character := range host {
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '.' || character == '-') {
			return ""
		}
	}
	return host
}
