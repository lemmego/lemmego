package inputs

import (
	"lemmego.org/app"
)

type LoginInput struct {
	Email    string `json:"email" form:"email"`
	Password string `json:"password" form:"password"`
	// Remember keeps the browser signed in after it restarts: a "Remember
	// me" checkbox, given to auth.Attempt as auth.Remember(in.Remember).
	Remember bool `json:"remember" form:"remember"`
}

func (i *LoginInput) Validate(c app.Context) error {
	v := c.Validator()
	v.Field("email", i.Email).Email()
	v.Field("password", i.Password).Required()
	return v.Validate()
}
