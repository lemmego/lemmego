package apptest

import (
	"fmt"
	"reflect"
	"strconv"
)

// ActingAs authenticates every request this App sends from now on as user,
// until another ActingAs; ActingAs(nil) sends them as a guest again.
//
//	user := a.Create(factories.User)
//	a.ActingAs(user)
//	a.Get(a.Route("api.me")).Send().AssertStatus(200)
//
// user is a model — its id is what its GetID() string method returns, or
// else its ID field — or the id itself, a string or an integer. The request
// carries a verified subject and the application's own UserLoader resolves
// it, as for a signed-in session or a token, so the handler receives the
// concrete user type it would in production. Request.ActingAs does the same
// for one request.
func (a *App) ActingAs(user any) *App {
	a.t.Helper()
	id, err := subjectOf(user)
	if err != nil {
		a.t.Fatalf("apptest: ActingAs: %v", err)
	}
	a.actingAs = id
	return a
}

// identified is a model that names its own id, as auth's UserProvider does.
type identified interface{ GetID() string }

// subjectOf is the id ActingAs authenticates as: "" for nil (a guest).
func subjectOf(user any) (string, error) {
	if v := reflect.ValueOf(user); v.Kind() == reflect.Pointer && v.IsNil() {
		return "", nil // a nil *User is no user
	}
	switch u := user.(type) {
	case nil:
		return "", nil
	case string:
		return u, nil
	case identified:
		return u.GetID(), nil
	}
	v := reflect.ValueOf(user)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case reflect.String:
		return v.String(), nil
	case reflect.Struct:
		// A value whose GetID has a pointer receiver: ask a copy.
		copied := reflect.New(v.Type())
		copied.Elem().Set(v)
		if u, ok := copied.Interface().(identified); ok {
			return u.GetID(), nil
		}
		if field := v.FieldByName("ID"); field.IsValid() && field.CanInterface() {
			if id, ok := field.Interface().(fmt.Stringer); ok { // a UUID
				return id.String(), nil
			}
			if field.Kind() != reflect.Struct {
				return subjectOf(field.Interface())
			}
		}
	}
	return "", fmt.Errorf("cannot tell the id of a %T: give the user (a model with a GetID() string method or an ID field) or its id", user)
}
