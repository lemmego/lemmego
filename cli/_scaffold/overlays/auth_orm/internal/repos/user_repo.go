package repos

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/lemmego/lemmego/internal/models"
	"lemmego.org/app"
	"lemmego.org/auth"
	"lemmego.org/orm"
)

// UserRepository needs no handle: each method runs on the connection, or the
// transaction, its context carries.
type UserRepository struct{}

// User returns the repository. It takes the application to match the other
// connectors' repositories; the connection comes from each call's context.
func User(app.App) *UserRepository {
	return &UserRepository{}
}

// Create inserts a user. The ORM runs the model's BeforeCreate hook itself, so
// the password is hashed without the repository having to remember to do it.
func (r *UserRepository) Create(ctx context.Context, user *models.User) error {
	_, err := orm.Model[models.User]().Create(ctx, user)
	return err
}

func (r *UserRepository) FindByEmail(ctx context.Context, email string) (*models.User, error) {
	return orm.Model[models.User]().Where(orm.Eq("email", email)).First(ctx)
}

// ForLogin is the account that signs in with email, or nil when there is
// none. No account is not an error: the login hands nil to auth.Login, which
// fails it exactly as it fails a wrong password — after the same password
// comparison — so neither the answer nor its timing says which emails have
// accounts. Any other failure is returned.
func (r *UserRepository) ForLogin(ctx context.Context, email string) (auth.UserProvider, error) {
	user, err := r.FindByEmail(ctx, email)
	switch {
	case errors.Is(err, orm.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return user, nil
}

func (r *UserRepository) ExistsByEmail(ctx context.Context, email string) (bool, error) {
	return orm.Model[models.User]().Where(orm.Eq("email", email)).Exists(ctx)
}

// FindByID resolves the identifier a credential carries back to a row.
//
// auth works in string ids — a JWT subject is a string, and UserProvider.GetID
// returns one — and this is the single place that knows the column behind it
// is a uint64.
//
// An id that does not parse is a user that does not exist, not a failure. A
// credential issued before the identifier format changed, or a fabricated one,
// lands here; reporting it as an error would make auth answer 503, so on the
// day of an upgrade a wave of stale tokens would read as an outage instead of
// asking one person to sign in again.
func (r *UserRepository) FindByID(ctx context.Context, id string) (*models.User, error) {
	pk, err := strconv.ParseUint(id, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: %q is not a user id", auth.ErrUserNotFound, id)
	}
	user, err := orm.Model[models.User]().Where(orm.Eq("id", pk)).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		return nil, fmt.Errorf("%w: id %d", auth.ErrUserNotFound, pk)
	}
	return user, err
}
