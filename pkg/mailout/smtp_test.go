package mailout

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSMTPCompatibility(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	for _, scenario := range []struct {
		name                                  string
		advertise, rejectTLS, rejectRecipient bool
		dropQuit, dropAcceptance              bool
		version                               uint16
		attempts                              int
	}{
		{name: "no TLS", attempts: 1},
		{name: "broken STARTTLS", advertise: true, rejectTLS: true, attempts: 3},
		{name: "untrusted certificate", advertise: true, version: tls.VersionTLS12, attempts: 3},
		{name: "legacy TLS", advertise: true, version: tls.VersionTLS10, attempts: 3},
		{name: "recipient rejected without retry", rejectRecipient: true, attempts: 1},
		{name: "accepted DATA with lost QUIT response", dropQuit: true, attempts: 1},
		{name: "lost DATA acceptance", dropAcceptance: true, attempts: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			connections := make(chan net.Conn)
			sender := pipeSMTPSender(connections)
			sender.reports = make(chan SMTPReport, 1)
			result := make(chan int, 1)
			go func() {
				messages := 0
				defer func() { result <- messages }()
				for attempt := 0; attempt < scenario.attempts; attempt++ {
					connection, available := <-connections
					if !available {
						return
					}
					func() {
						defer connection.Close()
						_ = connection.SetDeadline(time.Now().Add(4 * time.Second))
						reader := bufio.NewReader(connection)
						fmt.Fprint(connection, "220 test SMTP\r\n")
						encrypted := false
						for {
							command, readErr := reader.ReadString('\n')
							if readErr != nil {
								return
							}
							switch {
							case strings.HasPrefix(command, "EHLO"):
								if scenario.advertise && !encrypted {
									fmt.Fprint(connection, "250-test\r\n250 STARTTLS\r\n")
								} else {
									fmt.Fprint(connection, "250 test\r\n")
								}
							case strings.HasPrefix(command, "STARTTLS"):
								if scenario.rejectTLS {
									fmt.Fprint(connection, "454 TLS unavailable\r\n")
									continue
								}
								fmt.Fprint(connection, "220 ready\r\n")
								secured := tls.Server(connection, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: scenario.version, MaxVersion: scenario.version, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_RSA_WITH_AES_128_CBC_SHA}})
								if handshakeErr := secured.Handshake(); handshakeErr != nil {
									return
								}
								connection = secured
								reader = bufio.NewReader(connection)
								encrypted = true
							case strings.HasPrefix(command, "MAIL"):
								fmt.Fprint(connection, "250 sender accepted\r\n")
							case strings.HasPrefix(command, "RCPT"):
								if scenario.rejectRecipient {
									fmt.Fprint(connection, "550 unknown recipient\r\n")
								} else {
									fmt.Fprint(connection, "250 recipient accepted\r\n")
								}
							case strings.HasPrefix(command, "DATA"):
								fmt.Fprint(connection, "354 send message\r\n")
								for {
									line, bodyErr := reader.ReadString('\n')
									if bodyErr != nil {
										return
									}
									if line == ".\r\n" {
										break
									}
								}
								messages++
								if scenario.dropAcceptance {
									return
								}
								fmt.Fprint(connection, "250 queued\r\n")
							case strings.HasPrefix(command, "QUIT"):
								if scenario.dropQuit {
									return
								}
								fmt.Fprint(connection, "221 bye\r\n")
								return
							default:
								return
							}
						}
					}()
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := sender.sendToEndpoint(ctx, "localhost", "localhost:25", "sender@example.org", "recipient@example.net", []byte("Subject: test\r\n\r\ncode\r\n"))
			close(connections)
			if (err != nil) != (scenario.rejectRecipient || scenario.dropAcceptance) {
				t.Fatalf("delivery: %v", err)
			}
			report := <-sender.reports
			if report.Server != "localhost" {
				t.Fatalf("SMTP endpoint should omit an unavailable pipe port: %+v", report)
			}
			if scenario.rejectRecipient {
				if report.Code != "550" || report.Reply != "User unknown" {
					t.Fatalf("SMTP rejection was not retained: %+v", report)
				}
			} else if scenario.dropAcceptance {
				if !errors.Is(err, ErrAcceptanceUnknown) || !IsPermanentFailure(err) || report.Stage != "acceptance" {
					t.Fatalf("ambiguous SMTP result must stop retries: %+v, %v", report, err)
				}
			} else if report.Code != "250" || report.Reply != "OK" {
				t.Fatalf("final DATA acceptance was not retained: %+v", report)
			}
			count := <-result
			if (!scenario.rejectRecipient && count != 1) || (scenario.rejectRecipient && count != 0) {
				t.Fatalf("messages delivered: %d", count)
			}
		})
	}
}

func TestSMTPCancellationClosesConnection(t *testing.T) {
	connections := make(chan net.Conn)
	sender := pipeSMTPSender(connections)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		connection, available := <-connections
		if !available {
			return
		}
		defer connection.Close()
		cancel()
		_, _ = io.Copy(io.Discard, connection)
	}()
	started := time.Now()
	err := sender.sendToEndpoint(ctx, "localhost", "localhost:25", "sender@example.org", "recipient@example.net", nil)
	if err == nil || time.Since(started) > time.Second {
		t.Fatalf("cancellation did not stop SMTP promptly: %v", err)
	}
	<-closed
}

func pipeSMTPSender(connections chan<- net.Conn) DirectSender {
	return DirectSender{DialTimeout: time.Second, dialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		select {
		case connections <- server:
			return client, nil
		case <-ctx.Done():
			client.Close()
			server.Close()
			return nil, ctx.Err()
		}
	}}
}

func TestSMTPUsesConfiguredSourceIP(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sourceSeen := make(chan string, 1)
	go func() {
		connection, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer connection.Close()
		sourceSeen <- connection.RemoteAddr().String()
		_, _ = fmt.Fprint(connection, "550 test stop after connection\r\n")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	source := net.ParseIP("127.0.0.1")
	sender := DirectSender{SourceIP: source}
	_ = sender.sendToEndpoint(ctx, "localhost", listener.Addr().String(), "sender@fixture-org.sitebrush.com", "recipient@fixture-net.sitebrush.com", nil)
	select {
	case address := <-sourceSeen:
		host, _, err := net.SplitHostPort(address)
		if err != nil || !source.Equal(net.ParseIP(host)) {
			t.Fatalf("unexpected SMTP peer: %s (%v)", address, err)
		}
	default:
		t.Fatal("configured source could not open the SMTP connection")
	}
}
