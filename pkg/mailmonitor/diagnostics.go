package mailmonitor

import (
	"encoding/json"
	"errors"
	"net/mail"
	"strings"
)

// Structured details fit the existing journal storage and synchronization
// envelope. They do not change the mail relay or NetChan protocols.
type Diagnostic struct {
	Sender      string `json:"sender,omitempty"`
	Transport   string `json:"transport,omitempty"`
	ClientIP    string `json:"client_ip,omitempty"`
	SMTPServer  string `json:"smtp_server,omitempty"`
	SMTPStage   string `json:"smtp_stage,omitempty"`
	SMTPReply   string `json:"smtp_reply,omitempty"`
	SMTPCode    string `json:"smtp_code,omitempty"`
	Failure     string `json:"failure,omitempty"`
	Identifiers string `json:"diagnostic,omitempty"`
}

func (diagnostic Diagnostic) String() string {
	diagnostic.Sender = JournalMailbox(diagnostic.Sender)
	diagnostic.Transport = boundedField(diagnostic.Transport, 64)
	diagnostic.ClientIP = boundedField(diagnostic.ClientIP, 45)
	diagnostic.SMTPServer = boundedField(diagnostic.SMTPServer, 253)
	diagnostic.SMTPCode = boundedField(diagnostic.SMTPCode, 3)
	diagnostic.SMTPStage = boundedField(diagnostic.SMTPStage, 16)
	diagnostic.SMTPReply = boundedField(diagnostic.SMTPReply, 64)
	diagnostic.Failure = boundedField(diagnostic.Failure, 64)
	if diagnostic.SMTPReply != "" {
		diagnostic.Failure = ""
	}
	payload, _ := json.Marshal(diagnostic)
	if len(payload) > 500 {
		diagnostic.Identifiers = ""
		payload, _ = json.Marshal(diagnostic)
	}
	// Escaped Unicode and punctuation can exceed the byte budget even when
	// every field fits its own limit. Shrink whole fields, keeping valid JSON.
	for len(payload) > 500 {
		longest := &diagnostic.SMTPServer
		for _, field := range []*string{&diagnostic.Transport, &diagnostic.ClientIP, &diagnostic.SMTPReply, &diagnostic.Failure} {
			if len(*field) > len(*longest) {
				longest = field
			}
		}
		if *longest == "" {
			diagnostic.Sender = ""
		} else {
			*longest = boundedField(*longest, len(*longest)/2)
		}
		payload, _ = json.Marshal(diagnostic)
	}
	return string(payload)
}

// Keep only the envelope address; display names may contain arbitrary text.
func JournalMailbox(raw string) string {
	address, err := mail.ParseAddress(raw)
	if err != nil || len(address.Address) > 254 || !strings.Contains(address.Address, "@") {
		return ""
	}
	return boundedField(address.Address, 254)
}

func safeEventDetail(detail string) string {
	var diagnostic Diagnostic
	if json.Unmarshal([]byte(detail), &diagnostic) != nil || diagnostic.Sender == "" {
		return SafeError(errors.New(detail))
	}
	sender := JournalMailbox(diagnostic.Sender)
	diagnostic.Sender = ""
	var safe Diagnostic
	if err := json.Unmarshal([]byte(SafeError(errors.New(diagnostic.String()))), &safe); err != nil {
		return SafeError(errors.New(diagnostic.String()))
	}
	safe.Sender = sender
	return safe.String()
}

func (event Event) Diagnostic() Diagnostic {
	var diagnostic Diagnostic
	if json.Unmarshal([]byte(event.Detail), &diagnostic) == nil {
		return diagnostic
	}
	if event.Detail == "transport=smtp" {
		return Diagnostic{Identifiers: event.Detail}
	}
	// Older rows retain their audit details, while the main journal only shows
	// transport information that those rows actually recorded.
	for _, field := range strings.Fields(event.Detail) {
		if strings.HasPrefix(field, "transport=netchan") {
			diagnostic.Transport = strings.TrimPrefix(field, "transport=")
			diagnostic.Identifiers = event.Detail
		} else if field == "transport=https" {
			diagnostic.Transport = "https"
			diagnostic.Identifiers = event.Detail
		}
	}
	if event.Detail != "" && diagnostic.Transport == "" && (event.Stage == "failed" || event.Stage == "retry" || strings.HasSuffix(event.Stage, "_failed")) {
		diagnostic.Failure = "Delivery failed"
	}
	return diagnostic
}

func (event Event) DisplayStage() string {
	if event.Stage == "transport_sent" {
		return "sent"
	}
	if event.Stage == "accepted" && event.AcceptedBy == "central_relay" {
		return "sent"
	}
	if strings.HasPrefix(event.SMTPCode, "5") {
		return "rejected"
	}
	if event.Stage == "retry" || strings.HasPrefix(event.SMTPCode, "4") {
		return "temporary_failure"
	}
	return event.Stage
}
