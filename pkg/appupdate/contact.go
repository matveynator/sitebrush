package appupdate

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/matveynator/netchan/v2"
	"github.com/matveynator/netchan/v2/pkg/transport"
)

// Once the application has received a one-shot reply, teardown must release its
// admission slot promptly even if the peer's physical transport has vanished.
const contactCloseGrace = 250 * time.Millisecond

func closeContact[T any](contact *netchan.Channel[T], grace time.Duration) {
	if contact == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		close(contact.Send)
	}()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-contact.Done:
	case <-timer.C:
		_ = contact.Abort()
	}
}

type Request struct {
	Action       string
	ManifestHash string
	Reply        chan<- Response
	Child        chan<- ChildTask
	Detail       string
	abandoned    <-chan struct{}
}

type ChildTask struct {
	Action string
	Reply  chan<- ChildResult
}
type ChildResult struct {
	Error   string
	Address string
	Nonce   string
}

// NetChan revokes send capabilities by closing their local bridge. Go has no
// atomic "is open" test for a send; recovery is confined to this transport
// boundary and always becomes an explicit failed communication result.
func sendChannel[T any](channel chan<- T, message T, stop <-chan struct{}, timeout time.Duration) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("channel contact terminated")
		}
	}()
	if channel == nil {
		return errors.New("missing response channel")
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-stop:
		return errors.New("channel session stopped")
	default:
	}
	select {
	case channel <- message:
		return nil
	case <-stop:
		return errors.New("channel session stopped")
	case <-timer.C:
		return errors.New("channel contact timed out")
	}
}

func ReplyChild(task ChildTask, result ChildResult, stop <-chan struct{}) error {
	return sendChannel(task.Reply, result, stop, time.Second)
}

// ChildContact transfers a private session capability to the supervisor. The
// channel stays alive with the child, including throughout probation.
func ChildContact(storagePath string, tasks chan ChildTask, stop <-chan struct{}) error {
	store, err := os.OpenRoot(filepath.Join(storagePath, Directory))
	if err != nil {
		return err
	}
	defer store.Close()
	configuration, err := tlsIdentity(store, false)
	if err != nil {
		return err
	}
	connection, err := netchan.Dial[wireRequest](Address(storagePath), netchan.Config{Capacity: 4, TLS: configuration})
	if err != nil {
		return err
	}
	defer connection.Abort()
	session := make(chan wireChildTask, 8)
	bridgeStop := make(chan struct{})
	bridgeDone := make(chan struct{})
	go receiveChildWire(session, tasks, bridgeStop, bridgeDone)
	defer func() { close(bridgeStop); <-bridgeDone }()
	if err := sendChannel(connection.Send, wireRequest{Protocol: Protocol, Action: "attach", Child: session}, stop, 5*time.Second); err != nil {
		return err
	}
	select {
	case response, open := <-connection.Receive:
		if !open {
			return errors.New("supervisor reply contact terminated")
		}
		if _, err := decodeContactResult(response); err != nil {
			return err
		}
	case <-stop:
		return nil
	case <-bridgeDone:
		return errors.New("child lifecycle contact terminated")
	case <-connection.Done:
		return errors.New("supervisor contact lost")
	}
	select {
	case <-stop:
		return nil
	case <-bridgeDone:
		return errors.New("child lifecycle contact terminated")
	case <-connection.Done:
		return errors.New("supervisor contact lost")
	}
}

type Response struct {
	Detail string `json:"detail,omitempty"`
	State  State
	Error  string
}

type identity struct {
	Certificate []byte
	Key         []byte
}

func Address(storagePath string) string {
	canonical, err := filepath.EvalSymlinks(storagePath)
	if err != nil {
		canonical = filepath.Clean(storagePath)
	}
	absolute, err := filepath.Abs(canonical)
	if err == nil {
		canonical = absolute
	}
	digest := sha256.Sum256([]byte(canonical))
	return fmt.Sprintf("127.0.0.1:%d", 20000+int(binary.BigEndian.Uint16(digest[:2]))%30000)
}

func tlsIdentity(store *os.Root, create bool) (*tls.Config, error) {
	var credentials identity
	payload, err := readLimitedFile(store, "identity.json", 64<<10)
	if errors.Is(err, os.ErrNotExist) && create {
		privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if err != nil {
			return nil, err
		}
		certificate := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "SiteBrush update supervisor"}, DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &privateKey.PublicKey, privateKey)
		if err != nil {
			return nil, err
		}
		keyDER, err := x509.MarshalECPrivateKey(privateKey)
		if err != nil {
			return nil, err
		}
		credentials = identity{Certificate: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), Key: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})}
		// Exclusive creation makes simultaneous first starts fail closed instead
		// of replacing the identity of an already-listening supervisor.
		file, err := store.OpenFile("identity.json", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		payload, err = json.Marshal(credentials)
		if err == nil {
			_, err = file.Write(payload)
		}
		if err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if err := syncDirectory(store, "."); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(payload, &credentials); err != nil {
		return nil, err
	}
	certificate, err := tls.X509KeyPair(credentials.Certificate, credentials.Key)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(credentials.Certificate) {
		return nil, errors.New("invalid supervisor identity")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}, RootCAs: pool, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, ServerName: "localhost"}, nil
}

// Exchange returns through a consumer-owned reply channel. No network request
// can acquire ownership of an operation simply by supplying a callback address.
func Exchange(storagePath string, request Request, stop <-chan struct{}, observers ...func(ContactEvent)) (Response, error) {
	diagnostics := &contactDiagnostics{address: Address(storagePath), failures: make(chan error, 16), stop: stop}
	if len(observers) != 0 {
		diagnostics.observe = observers[0]
	}
	select {
	case <-stop:
		return Response{}, errors.New("update request canceled")
	default:
	}
	store, err := os.OpenRoot(filepath.Join(storagePath, Directory))
	if err != nil {
		diagnostics.record("identity-unavailable", err)
		return Response{}, err
	}
	defer store.Close()
	configuration, err := tlsIdentity(store, false)
	if err != nil {
		diagnostics.record("identity-unavailable", err)
		return Response{}, err
	}
	connectionConfig := netchan.Config{
		Capacity: 4, TLS: configuration,
		Transports: []transport.Driver{diagnosticContactDriver{diagnostics: diagnostics}},
	}
	connection, err := netchan.Dial[wireRequest](Address(storagePath), connectionConfig)
	if err != nil {
		select {
		case <-stop:
			diagnostics.record("session-canceled", err)
			return Response{}, errors.New("update request canceled")
		default:
		}
		return Response{}, diagnostics.failure("netchan-dial", fmt.Errorf("update supervisor NetChan dial: %w", err))
	}
	diagnostics.record("root-channel-open", nil)
	graceful := false
	defer func() {
		if graceful {
			diagnostics.record("graceful-close", nil)
			closeContact(connection, contactCloseGrace)
		} else {
			diagnostics.record("abort", nil)
			_ = connection.Abort()
		}
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	if err := sendChannel(connection.Send, wireRequest{Protocol: Protocol, Action: request.Action, ManifestHash: request.ManifestHash, Detail: request.Detail}, stop, 5*time.Second); err != nil {
		select {
		case <-stop:
			return Response{}, err
		default:
		}
		if err.Error() == "channel contact timed out" {
			err = errors.Join(err, os.ErrDeadlineExceeded)
		} else if err.Error() == "channel contact terminated" {
			err = errors.Join(err, net.ErrClosed)
		}
		return Response{}, diagnostics.failure("request-send", err)
	}
	diagnostics.record("request-sent", nil)
	// NetChan can close a logical session before delivering a response.
	// Preserve its transport error instead of masking it as a generic
	// "channel closed". A transient transport error can be retried by
	// NetChan, so only report it when the session actually ends.
	var transportError error
	acceptResponse := func(response wireRequest) (Response, error) {
		graceful = true
		result, decodeErr := decodeContactResult(response)
		if decodeErr != nil {
			diagnostics.record("target-rejected", decodeErr)
		} else {
			diagnostics.record("reply-received", nil)
		}
		return result, decodeErr
	}
	transportErrors := connection.Errors
	for {
		select {
		case response, open := <-connection.Receive:
			if !open {
				return Response{}, diagnostics.failure("reply-closed", contactFailure("supervisor reply contact terminated", firstContactFailure(transportError)))
			}
			return acceptResponse(response)
		case problem, open := <-transportErrors:
			if !open {
				transportErrors = nil
			} else if problem != nil {
				transportError = problem
				diagnostics.record("logical-session-error", problem)
			}
		case <-stop:
			diagnostics.record("session-canceled", nil)
			return Response{}, errors.New("update request canceled")
		case <-connection.Done:
			// A committed reply can still be buffered when the peer closes.
			select {
			case response, open := <-connection.Receive:
				if open {
					return acceptResponse(response)
				}
			default:
			}
			return Response{}, diagnostics.failure("session-closed", contactFailure("update supervisor disconnected", firstContactFailure(transportError)))
		case <-timer.C:
			return Response{}, diagnostics.failure("reply-timeout", contactFailure("update supervisor timed out", errors.Join(os.ErrDeadlineExceeded, transportError)))
		}
	}
}

func contactFailure(message string, transportError error) error {
	if transportError != nil {
		return fmt.Errorf("%s: %w", message, transportError)
	}
	return errors.New(message)
}

func firstContactFailure(problem error) error {
	if problem != nil {
		return problem
	}
	return net.ErrClosed
}
