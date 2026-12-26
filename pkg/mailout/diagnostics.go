package mailout

import (
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"syscall"
)

const AcceptanceUnknown = "SMTP acceptance could not be confirmed"

var ErrAcceptanceUnknown = errors.New(AcceptanceUnknown)

// Reports belong to the delivery consumer. Only protocol metadata and recognized
// reply summaries cross this boundary; an SMTP peer can reflect message secrets.
type SMTPReport struct {
	Stage       string `json:"smtp_stage,omitempty"`
	MX          string `json:"mx,omitempty"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Server      string `json:"smtp_server,omitempty"`
	Code        string `json:"smtp_code,omitempty"`
	Reply       string `json:"smtp_reply,omitempty"`
	Failure     string `json:"failure,omitempty"`
}

func (report SMTPReport) publish(replies chan<- SMTPReport) {
	if replies == nil {
		return
	}
	defer func() { _ = recover() }()
	select {
	case replies <- report:
	default:
	}
}

func smtpServer(connection net.Conn, host string) string {
	if address, ok := connection.RemoteAddr().(*net.TCPAddr); ok && address.Port > 0 {
		return net.JoinHostPort(host, strconv.Itoa(address.Port))
	}
	return host
}

func smtpReply(code int, reply string) string {
	// Never retain arbitrary peer prose: even an apparently harmless response can
	// contain passwords, short codes, credentials or an echoed message body.
	normalized := strings.ToLower(strings.TrimSpace(reply))
	if fields := strings.Fields(normalized); len(fields) > 1 && strings.Count(fields[0], ".") == 2 {
		switch fields[0] {
		case "5.1.1":
			return "5.1.1 · User unknown"
		case "4.2.2", "5.2.2":
			return fields[0] + " · Mailbox full"
		case "5.7.1":
			switch {
			case strings.Contains(normalized, "ipv6 sending guidelines"), strings.Contains(normalized, "ptr record"):
				return "5.7.1 · Reverse DNS or IPv6 authentication"
			case strings.Contains(normalized, "not authorized to send email directly"):
				return "5.7.1 · Source IP disallowed for direct sending"
			case strings.Contains(normalized, "low reputation"):
				return "5.7.1 · Sender reputation"
			default:
				return "5.7.1 · Delivery not authorized"
			}
		case "4.7.23", "5.7.25":
			return fields[0] + " · Reverse DNS does not match"
		case "4.7.24":
			return fields[0] + " · SPF record needs review"
		case "4.7.26", "5.7.26":
			return fields[0] + " · Sender unauthenticated"
		case "4.7.27", "5.7.27":
			return fields[0] + " · SPF validation failed"
		}
		normalized = strings.Join(fields[1:], " ")
	}
	switch normalized {
	case "ok", "accepted", "message accepted", "message accepted for delivery", "queued", "queued for delivery":
		return "OK"
	case "user unknown", "unknown user", "unknown recipient", "no such user", "mailbox unavailable", "recipient not found":
		return "User unknown"
	case "try again later", "please try again later", "temporarily unavailable", "temporary failure":
		return "Try again later"
	case "relay access denied", "relaying denied", "relay denied":
		return "Relay denied"
	case "mailbox full", "quota exceeded":
		return "Mailbox full"
	case "authentication required", "authentication failed":
		return "Authentication failed"
	}
	// These summaries are derived from protocol codes, never invented peer text.
	switch code {
	case 250:
		return "Message accepted"
	case 421, 450, 451, 452:
		return "Temporary SMTP failure"
	case 550, 551, 552, 553, 554:
		return "Message rejected"
	default:
		return "SMTP response"
	}
}

type smtpDeliveryError struct {
	report SMTPReport
	cause  error
}

func (err smtpDeliveryError) Error() string {
	return fmt.Sprintf("SMTP %s %s %s", err.report.Server, err.report.Code, firstDiagnostic(err.report.Reply, err.report.Failure))
}

func (err smtpDeliveryError) Unwrap() error { return err.cause }

func firstDiagnostic(reply, failure string) string {
	if reply != "" {
		return reply
	}
	return failure
}

func smtpFailure(report SMTPReport, err error) SMTPReport {
	if errors.Is(err, ErrAcceptanceUnknown) {
		report.Failure = ErrAcceptanceUnknown.Error()
		return report
	}
	if report.Stage == "connect" {
		report.Failure = ConnectionFailure(err)
	}
	var response *textproto.Error
	if errors.As(err, &response) {
		report.Code = strconv.Itoa(response.Code)
		report.Reply = smtpReply(response.Code, response.Msg)
		report.Failure = ""
	}
	return report
}

func SMTPFailure(err error) SMTPReport {
	var attempt smtpDeliveryError
	if errors.As(err, &attempt) {
		return attempt.report
	}
	return smtpFailure(SMTPReport{}, err)
}

// ConnectionFailure never exposes resolver responses or operating-system text.
func ConnectionFailure(err error) string {
	var lookup *net.DNSError
	var network net.Error
	switch {
	case errors.As(err, &lookup):
		return "Mail server DNS lookup failed"
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return "SMTP source address unavailable"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "SMTP connection refused"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "SMTP network unreachable"
	case errors.As(err, &network) && network.Timeout():
		return "Connection timed out"
	default:
		return "SMTP connection failed"
	}
}

// TransportDetails contains observed endpoints and normalized protocol results.
func (report SMTPReport) TransportDetails() string {
	if report.Server == "" {
		return ""
	}
	return fmt.Sprintf("transport=smtp mx=%s destination=%s source=%s protocol=%s network=tcp smtp_code=%s", report.MX, report.Destination, report.Source, report.Protocol, report.Code)
}
