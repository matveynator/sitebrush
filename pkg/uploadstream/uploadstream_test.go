package uploadstream

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUploadTraceNormalizesValidIDsAndSkipsInvalidLogEntries(t *testing.T) {
	const canonicalID = "00112233445566778899aabbccddeeff"
	invalidID := canonicalID[:30] + "\r\n"
	request := httptest.NewRequest(http.MethodPost, "/?files", nil)
	response := httptest.NewRecorder()
	var journal bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&journal)
	t.Cleanup(func() { log.SetOutput(previousWriter) })

	request.Header.Set(TraceHeader, invalidID)
	Log(request, "received", 0)
	if journal.Len() != 0 {
		t.Fatalf("invalid trace reached the journal: %q", journal.String())
	}
	StartTrace(response, request)
	replacement := response.Header().Get(TraceHeader)
	if _, valid := parseTraceID(replacement); !valid || request.Header.Get(TraceHeader) != replacement {
		t.Fatalf("invalid replacement trace: %q", replacement)
	}

	request.Header.Set(TraceHeader, strings.ToUpper(canonicalID))
	StartTrace(response, request)
	if response.Header().Get(TraceHeader) != canonicalID || request.Header.Get(TraceHeader) != canonicalID {
		t.Fatal("proxy and application did not get the same canonical trace")
	}
	Log(request, "stored", http.StatusOK)
	if !strings.Contains(journal.String(), "id="+canonicalID+" stage=stored status=200") {
		t.Fatalf("journal lost correlation ID: %q", journal.String())
	}
}
