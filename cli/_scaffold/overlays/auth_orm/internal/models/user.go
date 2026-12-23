package models

import (
	"context"
	"strconv"
	"time"

	"lemmego.org/utils"
)

// The orm tags name the primary key, which the ORM needs in order to address
// a row for Find, Update and Delete. The db tags are kept so the struct still
// works with anything reading those.
type User struct {
	ID       uint64 `json:"id" db:"id,omitempty" orm:"column:id;primaryKey;autoIncrement"`
	Email    string `json:"email" db:"email" orm:"column:email"`
	Name     string `json:"name" db:"name" orm:"column:name"`
	Password string `json:"-" db:"password" orm:"column:password"`
	// The ORM fills CreatedAt and UpdatedAt itself, in UTC: a time.Time
	// field with either name is stamped on insert when it is unset, and
	// UpdatedAt again on every update. UTC because the columns hold no
	// offset — a local time would be stored as its wall clock and read back
	// as UTC, off by the zone of whichever machine wrote it.
	CreatedAt time.Time `json:"created_at" db:"created_at" orm:"column:created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at" orm:"column:updated_at"`
}

func (u *User) GetID() string {
	return strconv.Itoa(int(u.ID))
}

func (u *User) GetUsername() string {
	return u.Email
}

func (u *User) GetPassword() string {
	return u.Password
}

func (u *User) BeforeCreate(ctx context.Context) error {
	if hashed, err := utils.Bcrypt(u.Password); err != nil {
		return err
	} else {
		u.Password = hashed
	}

	return nil
}
