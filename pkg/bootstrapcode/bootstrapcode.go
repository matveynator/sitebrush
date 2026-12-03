// Package bootstrapcode owns the short-lived first-administrator install code.
package bootstrapcode

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const codeFile = "storage/security/install-code.json"
const attemptsFile = "storage/security/install-code-attempts.json"

type record struct {
	ID      string `json:"id"`
	Digest  string `json:"digest"`
	Expires int64  `json:"expires"`
}

type attemptState struct {
	ID       string `json:"id"`
	Attempts int    `json:"attempts"`
	Consumed bool   `json:"consumed"`
}

type Request struct {
	Code    string
	Consume bool
	Reply   chan bool
	Session <-chan struct{}
}

// Issue keeps the bearer code off disk and returns it only to the installer.
func Issue(storagePath string, replace bool) (string, error) {
	if err := os.MkdirAll(storagePath, 0o700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(storagePath)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(codeFile), 0o700); err != nil {
		return "", err
	}
	if !replace {
		if _, err := root.Lstat(codeFile); err == nil {
			return "", nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	var previous record
	if stored, err := root.ReadFile(codeFile); err == nil {
		_ = json.Unmarshal(stored, &previous)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for {
		number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return "", err
		}
		code := fmt.Sprintf("%06d", number.Int64())
		if previous.matches(code) {
			continue
		}
		next := record{ID: rand.Text(), Expires: time.Now().Add(15 * time.Minute).Unix()}
		next.Digest = codeDigest(next.ID, code)
		if err := writeRecord(root, codeFile, next); err != nil {
			return "", err
		}
		return code, nil
	}
}

func codeDigest(id, code string) string {
	digest := sha256.Sum256([]byte(id + ":" + code))
	return hex.EncodeToString(digest[:])
}

func (current record) matches(code string) bool {
	return current.ID != "" && subtle.ConstantTimeCompare([]byte(current.Digest), []byte(codeDigest(current.ID, code))) == 1
}

func writeRecord(root *os.Root, name string, record any) error {
	stored, err := json.Marshal(record)
	if err != nil {
		return err
	}
	temporary := name + "." + rand.Text()
	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(temporary)
	_, writeErr := file.Write(stored)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return root.Rename(temporary, name)
}

// Start serializes attempts and consumption through one channel owner.
func Start(storagePath string, stop <-chan struct{}) chan<- Request {
	requests := make(chan Request)
	go func() {
		for {
			select {
			case request := <-requests:
				select {
				case <-request.Session:
					continue
				default:
				}
				valid := verify(storagePath, request.Code, request.Consume)
				select {
				case request.Reply <- valid:
				case <-request.Session:
				case <-stop:
					return
				}
			case <-stop:
				return
			}
		}
	}()
	return requests
}

func Verify(requests chan<- Request, code string, consume bool, stop <-chan struct{}) bool {
	if requests == nil || len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		return false
	}
	reply := make(chan bool, 1)
	select {
	case requests <- Request{Code: code, Consume: consume, Reply: reply, Session: stop}:
	case <-stop:
		return false
	}
	select {
	case valid := <-reply:
		return valid
	case <-stop:
		return false
	}
}

func verify(storagePath, code string, consume bool) bool {
	root, err := os.OpenRoot(storagePath)
	if err != nil {
		return false
	}
	defer root.Close()
	stored, err := root.ReadFile(codeFile)
	if err != nil {
		return false
	}
	var current record
	if json.Unmarshal(stored, &current) != nil || current.ID == "" || time.Now().Unix() >= current.Expires {
		return false
	}
	// The CLI replaces only the issued record. Attempts and consumption
	// belong to that issuance, so they cannot overwrite a concurrent rotation.
	state := attemptState{ID: current.ID}
	if encoded, err := root.ReadFile(attemptsFile); err == nil {
		if json.Unmarshal(encoded, &state) != nil {
			return false
		}
		if state.ID != current.ID {
			state = attemptState{ID: current.ID}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if state.Consumed || state.Attempts >= 8 {
		return false
	}
	valid := current.matches(code)
	if !valid || consume {
		state.Consumed = valid
		if !valid {
			state.Attempts++
		}
		if writeRecord(root, attemptsFile, state) != nil {
			return false
		}
	}
	latest, err := root.ReadFile(codeFile)
	return valid && err == nil && bytes.Equal(stored, latest)
}

// Fingerprint prints only the public certificate digest, never the private key.
func Fingerprint(storagePath string) (string, error) {
	root, err := os.OpenRoot(storagePath)
	if err != nil {
		return "", err
	}
	defer root.Close()
	certificate, err := root.ReadFile(filepath.Join("storage", "keys", "tls", "sitebrush-fallback.pem"))
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(certificate)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", fmt.Errorf("fallback certificate is invalid")
	}
	digest := sha256.Sum256(block.Bytes)
	return hex.EncodeToString(digest[:]), nil
}
