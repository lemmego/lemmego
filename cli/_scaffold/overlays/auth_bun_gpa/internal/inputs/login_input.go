package inputs

import (
	"github.com/lemmego/api/app"
)

type LoginInput struct {
	Email    string `json:"email" form:"email"`
	Password string `json:"password" form:"password"`
}

func (i *LoginInput) Validate(c app.Context) error {
	v := c.Validator()
	v.Field("email", i.Email).Email()
	v.Field("password", i.Password).Required()
	return v.Validate()
}
