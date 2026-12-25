package orm_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"lemmego.org/orm"
)

type keyedByInt struct {
	ID int64 `orm:"column:id;primaryKey"`
}

type keyedByString struct {
	Code string `orm:"column:code;primaryKey"`
}

type keyedByUUID struct {
	ID uuid.UUID `orm:"column:id;primaryKey"`
}

// A key written with FormatKey is read back by ParseKey as the key's own
// type, and a string that cannot be a key is ErrNotFound.
func TestFormatKeyAndParseKeyRoundTrip(t *testing.T) {
	id := uuid.MustParse("7c9e6679-7425-40de-944b-e07fc1f90ae7")
	for name, check := range map[string]func() (any, any, error){
		"int": func() (any, any, error) {
			s, err := orm.FormatKey(&keyedByInt{ID: 42})
			if err != nil {
				return nil, nil, err
			}
			k, err := orm.ParseKey[keyedByInt](s)
			return int64(42), k, err
		},
		"string": func() (any, any, error) {
			s, err := orm.FormatKey(&keyedByString{Code: "abc"})
			if err != nil {
				return nil, nil, err
			}
			k, err := orm.ParseKey[keyedByString](s)
			return "abc", k, err
		},
		"uuid": func() (any, any, error) {
			s, err := orm.FormatKey(&keyedByUUID{ID: id})
			if err != nil {
				return nil, nil, err
			}
			k, err := orm.ParseKey[keyedByUUID](s)
			return id, k, err
		},
	} {
		want, got, err := check()
		if err != nil || got != want {
			t.Errorf("%s: round trip = %v, %v; want %v", name, got, err, want)
		}
	}
	if _, err := orm.ParseKey[keyedByInt]("x"); !errors.Is(err, orm.ErrNotFound) {
		t.Errorf("ParseKey of a non-number = %v; want ErrNotFound", err)
	}
	if _, err := orm.FormatKey(&keyedByInt{}); err == nil {
		t.Error("FormatKey of a zero key returned no error")
	}
}
