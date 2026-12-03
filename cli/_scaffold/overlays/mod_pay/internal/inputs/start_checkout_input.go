package inputs

import "github.com/lemmego/api/app"

type StartCheckoutInput struct {
	PriceID   string `json:"price_id" form:"price_id"`
	Email     string `json:"email" form:"email"`
	Reference string `json:"reference" form:"reference"`
}

func (i *StartCheckoutInput) Validate(c app.Context) error {
	v := c.Validator()
	v.Field("price_id", i.PriceID).Required()
	v.Field("email", i.Email).Required().Email()
	v.Field("reference", i.Reference).Required()
	return v.Validate()
}
