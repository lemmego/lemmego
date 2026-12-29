package emailcheck

import (
	"context"
	"strings"
)

// NotDisposable is a validation rule, for the validator's Check, that fails
// with KeyDisposable when the field's address is disposable:
//
//	v.Field("email", i.Email).Required().Email().Check(emailcheck.NotDisposable(c))
//
// It uses the Checker ctx carries (see From). A value that is empty, nil or
// not an address with an "@" passes: Required and Email are the rules that
// have an opinion about those. It never reports an error, so it never makes
// the validator's Err non-nil.
func NotDisposable(ctx context.Context) func(any) (bool, string, error) {
	return func(value any) (bool, string, error) {
		address, ok := addressOf(value)
		if !ok {
			return true, "", nil
		}
		if From(ctx).Disposable(ctx, address) {
			return false, KeyDisposable, nil
		}
		return true, "", nil
	}
}

// ReceivesMail is a validation rule, for the validator's Check, that fails
// with KeyNoMail when the field's address has a domain that cannot receive
// mail:
//
//	v.Field("email", i.Email).Required().Email().Check(emailcheck.ReceivesMail(c))
//
// It uses the Checker ctx carries (see From), and ctx bounds the lookup, so
// pass the request's context. A lookup that cannot be answered passes. A
// value that is empty, nil or not an address with an "@" passes, as it does
// for NotDisposable.
func ReceivesMail(ctx context.Context) func(any) (bool, string, error) {
	return func(value any) (bool, string, error) {
		address, ok := addressOf(value)
		if !ok {
			return true, "", nil
		}
		if !From(ctx).ReceivesMail(ctx, address) {
			return false, KeyNoMail, nil
		}
		return true, "", nil
	}
}

// addressOf returns the address a field holds, from a string or a non-nil
// *string, and whether it is one the rules should look at.
func addressOf(value any) (string, bool) {
	var s string
	switch v := value.(type) {
	case string:
		s = v
	case *string:
		if v == nil {
			return "", false
		}
		s = *v
	default:
		return "", false
	}
	s = strings.TrimSpace(s)
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at == len(s)-1 {
		return "", false
	}
	return s, true
}
