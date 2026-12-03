package inputs

import "github.com/lemmego/api/app"

type SendWelcomeInput struct {
	Name  string `json:"name" form:"name"`
	Email string `json:"email" form:"email"`
}

func (i *SendWelcomeInput) Validate(c app.Context) error {
	v := c.Validator()
	v.Field("email", i.Email).Required().Email()
	return v.Validate()
}
