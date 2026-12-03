package bootstrapcode

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestInstallCodeAllowsValidSetupAfterFailedAttempts(t *testing.T) {
	storagePath := t.TempDir()
	code, err := Issue(storagePath, false)
	if err != nil || len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		t.Fatalf("issue code length=%d err=%v", len(code), err)
	}
	stop := make(chan struct{})
	defer close(stop)
	requests := Start(storagePath, stop)
	wrong := "000000"
	if wrong == code {
		wrong = "000001"
	}
	for range 7 {
		if Verify(requests, wrong, false, stop) {
			t.Fatal("incorrect install code accepted")
		}
	}
	if !Verify(requests, code, false, stop) || !Verify(requests, code, false, stop) {
		t.Fatal("correct install code rejected before account creation")
	}
	if !Verify(requests, code, true, stop) || Verify(requests, code, false, stop) {
		t.Fatal("consumed install code remained usable")
	}
}

func TestInstallCodeRotationClearsPersistentAttemptLimit(t *testing.T) {
	storagePath := t.TempDir()
	code, err := Issue(storagePath, false)
	if err != nil {
		t.Fatal(err)
	}
	wrong := "000000"
	if wrong == code {
		wrong = "000001"
	}
	firstSession := make(chan struct{})
	requests := Start(storagePath, firstSession)
	for range 8 {
		if Verify(requests, wrong, true, firstSession) {
			t.Fatal("incorrect install code accepted")
		}
	}
	close(firstSession)

	stop := make(chan struct{})
	defer close(stop)
	requests = Start(storagePath, stop)
	if Verify(requests, code, true, stop) {
		t.Fatal("attempt limit was lost after restart")
	}
	replacement, err := Issue(storagePath, true)
	if err != nil {
		t.Fatal(err)
	}
	if replacement == code || Verify(requests, code, false, stop) {
		t.Fatal("rotation left the previous code active")
	}
	if !Verify(requests, replacement, true, stop) || Verify(requests, replacement, true, stop) {
		t.Fatal("replacement code was unusable or accepted twice")
	}
}

func TestExpiredInstallCodeAndLegacyRecordAreRejected(t *testing.T) {
	storagePath := t.TempDir()
	if _, err := Issue(storagePath, false); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(storagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const code = "012345"
	for _, current := range []record{
		{ID: "expired", Digest: codeDigest("expired", code), Expires: time.Now().Add(-time.Minute).Unix()},
		{Digest: codeDigest("", code), Expires: time.Now().Add(time.Minute).Unix()},
	} {
		if err := writeRecord(root, codeFile, current); err != nil {
			t.Fatal(err)
		}
		if verify(storagePath, code, true) {
			t.Fatal("expired or legacy code accepted")
		}
	}
}
