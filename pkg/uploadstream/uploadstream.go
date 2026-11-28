// Package uploadstream keeps multipart transfers bounded by idle
// time without imposing a total duration limit on large files.
package uploadstream

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"log"
	"mime"
	"net/http"
	"time"
)

const IdleTimeout = 2 * time.Minute
const TraceHeader = "X-SiteBrush-Upload-ID"

type idleReadCloser struct {
	io.ReadCloser
	controller *http.ResponseController
}

func (reader idleReadCloser) Read(buffer []byte) (int, error) {
	if err := reader.controller.SetReadDeadline(time.Now().Add(IdleTimeout)); err != nil {
		return 0, err
	}
	return reader.ReadCloser.Read(buffer)
}

// BoundIdle replaces a server-wide total read deadline with a rolling body
// deadline. Callers keep their own authorization and byte limits.
func BoundIdle(w http.ResponseWriter, r *http.Request) error {
	controller := http.NewResponseController(w)
	if err := controller.SetReadDeadline(time.Now().Add(IdleTimeout)); err != nil {
		return err
	}
	r.Body = idleReadCloser{ReadCloser: r.Body, controller: controller}
	return nil
}

func ClearReadDeadline(w http.ResponseWriter) error {
	return http.NewResponseController(w).SetReadDeadline(time.Time{})
}

// IsFileUploadRequest is intentionally limited to the public file manager
// route; the backend remains responsible for authorization and quota checks.
func IsFileUploadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost || !r.URL.Query().Has("files") {
		return false
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && contentType == "multipart/form-data"
}

func IsMCPPost(r *http.Request) bool {
	if r.Method != http.MethodPost || !r.URL.Query().Has("mcp") || r.URL.Query().Get("oauth") != "" {
		return false
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && contentType == "application/json"
}

func StartTrace(w http.ResponseWriter, r *http.Request) {
	id, valid := parseTraceID(r.Header.Get(TraceHeader))
	if !valid {
		_, _ = rand.Read(id[:])
	}
	encoded := hex.EncodeToString(id[:])
	r.Header.Set(TraceHeader, encoded)
	w.Header().Set(TraceHeader, encoded)
	if r.ProtoMajor == 1 {
		_ = http.NewResponseController(w).EnableFullDuplex()
	}
}

func Log(r *http.Request, stage string, status int) {
	id, valid := parseTraceID(r.Header.Get(TraceHeader))
	if !valid {
		return
	}
	// Correlation uses the decoded identifier across proxy and application logs.
	log.Printf("FILE UPLOAD id=%x stage=%s status=%d content_length=%d", id, stage, status, r.ContentLength)
}

func parseTraceID(encoded string) ([16]byte, bool) {
	var id [16]byte
	if len(encoded) != hex.EncodedLen(len(id)) {
		return id, false
	}
	_, err := hex.Decode(id[:], []byte(encoded))
	return id, err == nil
}
