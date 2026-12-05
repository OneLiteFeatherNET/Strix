package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"unicode/utf8"

	"github.com/OneLiteFeatherNET/Strix/internal/store"
)

// reasonFlag is the flag that carries the reason of a suppression.
const reasonFlag = "--reason"

// maxReasonRunes is the longest reason a suppression accepts, counted in runes (bot-profiles spec).
const maxReasonRunes = 200

// Suppressor is the part of the store that the operator command needs. store.Store satisfies it.
type Suppressor interface {
	Suppress(ctx context.Context, ip netip.Addr, reason string) (store.SuppressResult, error)
}

// OpenFunc opens the store for one operator command. It returns the suppressor and the function
// that releases it. The function is called once, after the command, and only when err is nil.
type OpenFunc func(ctx context.Context, databaseURL string) (Suppressor, func(), error)

// Fixed errors of the operator command. They never carry the arguments, the reason, the address or
// the text of a store error, because the reason and the database URL must not reach the output.
var (
	errUnknownOption  = errors.New("suppress: unknown option")
	errReasonRepeated = errors.New("suppress: --reason is given more than once")
	errReasonNoValue  = errors.New("suppress: --reason needs a value")
	errOneAddress     = errors.New("suppress: exactly one IP address is required")
	errNoAddress      = errors.New("suppress: an IP address is required")
	errInvalidAddress = errors.New("suppress: the address is not a valid IP address")
	errAddressZone    = errors.New("suppress: the address must not carry a zone")
	errAddressCanon   = errors.New("suppress: the address must be in canonical form")
	errReasonMissing  = errors.New("suppress: --reason is required")
	errReasonEmpty    = errors.New("suppress: --reason must not be empty")
	errReasonTooLong  = errors.New("suppress: --reason must be at most 200 characters")
	errReasonEncoding = errors.New("suppress: --reason must be valid UTF-8 without NUL bytes")
	errOpenStore      = errors.New("suppress: the store could not be opened")
	errSuppressFailed = errors.New("suppress: the store did not accept the suppression")
)

// ParseSuppressArgs reads the arguments of `strix suppress`: exactly one IP address and the flag
// --reason, given as "--reason value" or "--reason=value", in any order. The address must parse,
// carry no zone and equal its own canonical form. The reason must not be empty or whitespace only,
// must have at most 200 runes, and must be valid UTF-8 without NUL bytes. The returned errors are
// fixed texts and never echo an argument.
func ParseSuppressArgs(args []string) (netip.Addr, string, error) {
	var (
		raw        string
		haveAddr   bool
		reason     string
		haveReason bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == reasonFlag:
			if haveReason {
				return netip.Addr{}, "", errReasonRepeated
			}
			if i+1 >= len(args) {
				return netip.Addr{}, "", errReasonNoValue
			}
			reason, haveReason = args[i+1], true
			i++
		case strings.HasPrefix(arg, reasonFlag+"="):
			if haveReason {
				return netip.Addr{}, "", errReasonRepeated
			}
			reason, haveReason = strings.TrimPrefix(arg, reasonFlag+"="), true
		case strings.HasPrefix(arg, "-"):
			return netip.Addr{}, "", errUnknownOption
		default:
			if haveAddr {
				return netip.Addr{}, "", errOneAddress
			}
			raw, haveAddr = arg, true
		}
	}
	if !haveAddr {
		return netip.Addr{}, "", errNoAddress
	}
	addr, err := parseCanonicalAddress(raw)
	if err != nil {
		return netip.Addr{}, "", err
	}
	if !haveReason {
		return netip.Addr{}, "", errReasonMissing
	}
	if err := checkReason(reason); err != nil {
		return netip.Addr{}, "", err
	}
	return addr, reason, nil
}

// parseCanonicalAddress parses raw as an IP address without zone whose text is its canonical form.
func parseCanonicalAddress(raw string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, errInvalidAddress
	}
	if addr.Zone() != "" {
		return netip.Addr{}, errAddressZone
	}
	if addr.String() != raw {
		return netip.Addr{}, errAddressCanon
	}
	return addr, nil
}

// checkReason enforces the rules of the reason. Empty and whitespace-only reasons are rejected.
func checkReason(reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errReasonEmpty
	}
	if !utf8.ValidString(reason) || strings.ContainsRune(reason, 0) {
		return errReasonEncoding
	}
	if utf8.RuneCountInString(reason) > maxReasonRunes {
		return errReasonTooLong
	}
	return nil
}

// RunSuppress suppresses the address named in args, using the store that open returns for
// databaseURL. The arguments are checked before the store is opened, so an invalid command changes
// nothing and connects to nothing. On success it prints only counts, or the already-suppressed line
// when the address was suppressed before. The reason and the address are never printed.
func RunSuppress(ctx context.Context, databaseURL string, args []string, out io.Writer, open OpenFunc) error {
	addr, reason, err := ParseSuppressArgs(args)
	if err != nil {
		return err
	}
	st, closeStore, err := open(ctx, databaseURL)
	if err != nil {
		return errOpenStore
	}
	defer closeStore()

	res, err := st.Suppress(ctx, addr, reason)
	if err != nil {
		return errSuppressFailed
	}
	if res.AlreadySuppressed {
		_, err = fmt.Fprintln(out, "already suppressed: nothing changed")
		return err
	}
	_, err = fmt.Fprintf(out, "suppressed: events=%d sessions=%d bots=%d\n", res.Events, res.Sessions, res.Bots)
	return err
}
