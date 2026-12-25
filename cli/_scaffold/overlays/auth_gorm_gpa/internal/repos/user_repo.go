package repos

import (
	"github.com/lemmego/lemmego/internal/models"
	"lemmego.org/gpa"
)

type UserRepository struct {
	gpa.MigratableRepository[models.User]
}

func User(instanceName ...string) *UserRepository {
	repo := SQLRepo[models.User](instanceName...)
	return &UserRepository{repo}
}
