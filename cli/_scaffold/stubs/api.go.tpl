package routes

import (
	"lemmego.org/app"
	{{- if .EnableAuth}}
	"fmt"

	"lemmego.org/auth"
	"lemmego.org/event"
	"github.com/lemmego/lemmego/internal/events"
	"github.com/lemmego/lemmego/internal/inputs"
	"github.com/lemmego/lemmego/internal/models"
	"github.com/lemmego/lemmego/internal/repos"
	{{- end}}
)

func ApiRoutes(a app.App) {
	r := a.Router()
	// Routes in this group are named api.ping, api.login …, so a client or a
	// test builds their URLs with c.URL("api.ping") rather than spelling paths.
	apiGroup := r.Group("/api").Name("api.")
	{
		apiGroup.Get("/ping", func(c app.Context) error {
			return c.JSON(app.M{"message": "pong"})
		}).Name("ping")
		{{- if .EnableAuth}}

		apiGroup.Post("/logout", func(c app.Context) error {
			auth.Logout(c)
			return c.JSON(app.M{"message": "Logged out successfully"})
		}).Name("logout")

		// UserAs is the typed accessor: the Users configured in
		// bootstrap/providers.go put a *models.User on the context, so this
		// reads back the application's own type rather than whatever shape
		// the credential happened to have. It is false for a token that
		// authenticates a machine and no user.
		apiGroup.Get("/me", auth.Protected, func(c app.Context) error {
			user, ok := auth.UserAs[*models.User](c)
			if !ok {
				return c.Error(403, fmt.Errorf("this endpoint needs a user, not a client credential"))
			}
			return c.JSON(app.M{"user": user})
		}).Name("me")

		apiGroup.Post("/register", func(c app.Context) error {
			input, err := c.Validate[inputs.RegisterInput]()
			if err != nil {
				return err
			}

			user := &models.User{
				Name:     input.Name,
				Email:    input.Email,
				Password: input.Password,
			}

			{{- if .EnableGPA}}
			if err := repos.User().Create(c, user); err != nil {
			{{- else}}
			if err := repos.User(a).Create(c, user); err != nil {
			{{- end}}
				return err
			}

			// internal/listeners hears it; their errors come back here.
			if err := event.Dispatch(c, events.UserRegistered{Name: user.Name, Email: user.Email}); err != nil {
				return err
			}

			return c.JSON(app.M{"user": user, "message": "registration successful"})
		}).Name("register")

		apiGroup.Post("/login", func(c app.Context) error {
			input, err := c.Validate[inputs.LoginInput]()
			if err != nil {
				return err
			}

			// One call: the lookup through the Users in bootstrap/providers.go,
			// the password check, a fresh session id, the JWT and, when the
			// box was ticked, a remember-me token. An email nobody has and a
			// wrong password get the same 422 on "email", in the same time,
			// so the answer does not say which emails have accounts.
			if err := auth.Attempt(c, input.Email, input.Password, auth.Remember(input.Remember)); err != nil {
				return err
			}

			user, _ := auth.UserAs[*models.User](c)
			return c.JSON(app.M{"message": "login successful", "token": auth.Token(c), "user": user})
		}).Name("login")
		{{- end}}
	}
}
