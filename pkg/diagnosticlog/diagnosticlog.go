package diagnosticlog

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSQLSummaryLength = 180

// SQLSummary keeps database diagnostics readable without logging complete
// statements that can contain large HTML payloads or tokens.
func SQLSummary(query string) string {
	fields := strings.FieldsFunc(strings.TrimSpace(query), func(nextRune rune) bool {
		return unicode.IsSpace(nextRune)
	})
	summary := strings.Join(fields, " ")
	if len(summary) <= maxSQLSummaryLength {
		return summary
	}
	return summary[:maxSQLSummaryLength] + "..."
}

func SafeLogValue(rawValue string) string {
	cleanValue := strings.ReplaceAll(rawValue, "\r", "")
	cleanValue = strings.ReplaceAll(cleanValue, "\n", "")
	cleanValue = strings.TrimSpace(cleanValue)
	if cleanValue == "" {
		return "-"
	}
	cleanValue = strings.Map(func(nextRune rune) rune {
		if unicode.IsControl(nextRune) {
			return -1
		}
		return nextRune
	}, cleanValue)
	if cleanValue == "" {
		return "-"
	}
	return cleanValue
}

// BoundedLine leaves room for the timestamp in a service journal pipe write.
func BoundedLine(message string) string {
	const limit = 480
	message = SafeLogValue(strings.ReplaceAll(message, "\n", " | "))
	if len(message) <= limit {
		return message
	}
	end := limit - len("…")
	for !utf8.RuneStart(message[end]) {
		end--
	}
	return message[:end] + "…"
}
