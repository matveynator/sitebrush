package dirprotect

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Link secrets and browser credentials use separate verifier namespaces.
const LinkPrefix = "sbpage_"

func LinkDigest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func BrowserCredential(link string) string { return LinkDigest("page browser session\x00" + link) }

func NewLink() string {
	var secret [32]byte
	rand.Read(secret[:])
	return LinkPrefix + base64.RawURLEncoding.EncodeToString(secret[:])
}

func LinkExpiry(term string, now time.Time) (int64, error) {
	switch term {
	case "hour":
		return now.Add(time.Hour).Unix(), nil
	case "forever":
		return 0, nil
	}
	days, err := strconv.ParseUint(strings.TrimSpace(term), 10, 31)
	if err != nil || days == 0 {
		return 0, errors.New("invalid duration")
	}
	return now.Unix() + int64(days)*86400, nil
}
