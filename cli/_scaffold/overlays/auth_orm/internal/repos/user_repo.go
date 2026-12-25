package repos

import (
	"context"

	"github.com/lemmego/lemmego/internal/models"
	"lemmego.org/app"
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

func (r *UserRepository) ExistsByEmail(ctx context.Context, email string) (bool, error) {
	return orm.Model[models.User]().Where(orm.Eq("email", email)).Exists(ctx)
}
