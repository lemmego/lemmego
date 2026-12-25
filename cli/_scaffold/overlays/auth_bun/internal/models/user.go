package models

import (
	"context"
	"strconv"
	"time"

	"lemmego.org/app"
	"lemmego.org/utils"
)

// The bun tag marks the generated key, which Bun needs in order to read the
// new id back after an insert; without it a registration answered id 0.
type User struct {
	ID        uint64    `json:"id" db:"id,omitempty" bun:"id,pk,autoincrement"`
	Email     string    `json:"email" db:"email"`
	Name      string    `json:"name" db:"name"`
	Password  string    `json:"-" db:"password"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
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

	// The application's clock, which a test can freeze (a.FreezeTime), and
	// UTC, because the columns hold no offset: a local time would be stored
	// as its wall clock and read back as UTC, off by the zone of whichever
	// machine wrote it.
	now := app.Now(ctx).UTC()
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	if u.UpdatedAt.IsZero() {
		u.UpdatedAt = now
	}

	return nil
}
