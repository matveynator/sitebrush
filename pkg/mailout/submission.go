package mailout

import (
	"context"
	"errors"
	"io"
	"net"
	"net/smtp"
	"os"
	"strings"
)

// Submission contains immutable settings for an administrator-selected SMTP relay.
type Submission struct {
	address      string
	username     string
	passwordFile string
}

func NewSubmission(address, username, passwordFile string) (Submission, error) {
	address, username, passwordFile = strings.TrimSpace(address), strings.TrimSpace(username), strings.TrimSpace(passwordFile)
	if address == "" && username == "" && passwordFile == "" {
		return Submission{}, nil
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || strings.ContainsAny(host, " \t\r\n/@") ||
		(port != "587" && port != "465") || username == "" || strings.ContainsAny(username, "\r\n\x00") || passwordFile == "" {
		return Submission{}, errors.New("SMTP submission requires a host:587 or host:465, a username, and a password file")
	}
	return Submission{address: address, username: username, passwordFile: passwordFile}, nil
}

func (relay Submission) Address() string { return relay.address }

func (relay Submission) Send(ctx context.Context, message Message) error {
	if relay.address == "" {
		return errors.New("SMTP submission relay is not configured")
	}
	recipient, err := parseSingleAddress(message.To)
	if err != nil {
		return invalidRecipient()
	}
	if _, err := validateRecipientDomain(addressDomain(recipient)); err != nil {
		return err
	}
	sender, err := parseSingleAddress(message.From)
	if err != nil {
		return PermanentError{Err: errors.New("invalid SMTP submission sender")}
	}
	password, err := relay.password()
	if err != nil {
		return err
	}
	host, port, _ := net.SplitHostPort(relay.address)
	mode := "submission"
	if port == "465" {
		mode = "submissions"
	}
	transport := DirectSender{auth: smtp.PlainAuth("", relay.username, password, host), reports: make(chan SMTPReport, 1)}
	payload := buildMessagePayloadWithID(sender, recipient, message.Subject, message.Body, message.HTMLBody, message.MessageID)
	err = transport.sendSMTP(ctx, host, relay.address, sender.Address, recipient.Address, payload, mode)
	select {
	case report := <-transport.reports:
		report.publish(message.Reports)
	default:
	}
	return err
}

func (relay Submission) password() (string, error) {
	info, err := os.Stat(relay.passwordFile)
	if err != nil {
		return "", errors.New("SMTP submission password file is unavailable")
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("SMTP submission password file must be a regular file")
	}
	file, err := os.Open(relay.passwordFile)
	if err != nil {
		return "", errors.New("SMTP submission password file is unavailable")
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("SMTP submission password file must be a regular file")
	}
	secret, err := io.ReadAll(io.LimitReader(file, 4097))
	password := strings.TrimRight(string(secret), "\r\n")
	if err != nil || len(secret) > 4096 || password == "" || strings.ContainsAny(password, "\r\n\x00") {
		return "", errors.New("invalid SMTP submission password file")
	}
	return password, nil
}
