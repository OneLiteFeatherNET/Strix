package api

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// defaultLimit is the page size of the bot list and the activity feed when limit is absent.
const defaultLimit = 50

// maxLimit is the largest page size of the bot list and the activity feed.
const maxLimit = 100

// maxQueryRunes is the longest accepted value of q, in characters.
const maxQueryRunes = 64

// errInvalidQuery reports a query string with malformed percent-encoding.
var errInvalidQuery = errors.New(msgInvalidQuery)

// msgInvalidQuery is the text of the error for a malformed query string.
const msgInvalidQuery = "invalid query string"

// paramError returns the error for an invalid parameter. Its text names the parameter and never
// the value the client sent.
func paramError(name string) error {
	return errors.New("invalid parameter: " + name)
}

// parseQuery splits a raw query string into its values. Unknown parameters are kept, so that the
// caller can ignore them. It fails when a key or a value is not valid percent-encoding.
func parseQuery(raw string) (url.Values, error) {
	values := make(url.Values)
	for raw != "" {
		var pair string
		pair, raw, _ = strings.Cut(raw, "&")
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		k, err := url.QueryUnescape(key)
		if err != nil {
			return nil, errInvalidQuery
		}
		v, err := url.QueryUnescape(value)
		if err != nil {
			return nil, errInvalidQuery
		}
		values[k] = append(values[k], v)
	}
	return values, nil
}

// single returns the value of a parameter that may occur at most once. present is false when the
// parameter is absent. A repeated parameter is an error that names it.
func single(q url.Values, name string) (value string, present bool, err error) {
	switch values := q[name]; len(values) {
	case 0:
		return "", false, nil
	case 1:
		return values[0], true, nil
	default:
		return "", false, paramError(name)
	}
}

// limitParam reads the limit parameter: an integer from 1 to 100, 50 when absent.
func limitParam(q url.Values) (int, error) {
	value, present, err := single(q, "limit")
	if err != nil {
		return 0, err
	}
	if !present {
		return defaultLimit, nil
	}
	if !isDigits(value) {
		return 0, paramError("limit")
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > maxLimit {
		return 0, paramError("limit")
	}
	return n, nil
}

// isDigits reports whether s is a non-empty run of ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// countryCode reports whether v is exactly two ASCII letters, in any case, and returns it in upper
// case.
func countryCode(v string) (string, bool) {
	if len(v) != 2 {
		return "", false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')) {
			return "", false
		}
	}
	return strings.ToUpper(v), true
}

// queryTextValid reports whether q has between 1 and 64 characters.
func queryTextValid(q string) bool {
	n := utf8.RuneCountInString(q)
	return n >= 1 && n <= maxQueryRunes
}

// asnValue reports whether v is a positive decimal integer that fits the ASN column, and returns it.
func asnValue(v string) (int32, bool) {
	if !isDigits(v) {
		return 0, false
	}
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil || n < 1 {
		return 0, false
	}
	return int32(n), true
}

// protocolValue reports whether v is a decimal integer from -1 to 100000, and returns its canonical
// decimal form, so that "0763" and "763" name one version.
func protocolValue(v string) (string, bool) {
	if !isDigits(strings.TrimPrefix(v, "-")) || len(strings.TrimPrefix(v, "-")) > 6 {
		return "", false
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < -1 || n > 100000 {
		return "", false
	}
	return strconv.Itoa(n), true
}

// brandValue reports whether v is 1 to 32 characters from A-Z, a-z, 0-9, '.', '_' and '-', and returns
// it lower-cased.
func brandValue(v string) (string, bool) {
	if len(v) < 1 || len(v) > 32 {
		return "", false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '.' && c != '_' && c != '-' {
			return "", false
		}
	}
	return strings.ToLower(v), true
}

// usernameValue reports whether v is 1 to 16 characters from A-Z, a-z, 0-9 and '_', and returns it
// lower-cased.
func usernameValue(v string) (string, bool) {
	if len(v) < 1 || len(v) > 16 {
		return "", false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !isASCIILetter(c) && !isASCIIDigit(c) && c != '_' {
			return "", false
		}
	}
	return strings.ToLower(v), true
}

// serverValue reports whether v is 1 to 255 characters without control characters or spaces, and
// returns it lower-cased.
func serverValue(v string) (string, bool) {
	n := utf8.RuneCountInString(v)
	if n < 1 || n > 255 {
		return "", false
	}
	for _, r := range v {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", false
		}
	}
	return strings.ToLower(v), true
}

// isASCIILetter reports whether c is an ASCII letter.
func isASCIILetter(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// isASCIIDigit reports whether c is an ASCII digit.
func isASCIIDigit(c byte) bool {
	return '0' <= c && c <= '9'
}
