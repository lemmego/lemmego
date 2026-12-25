package routes

import (
	"lemmego.org/app"
	{{- if .EnableAuth}}
	"errors"
	"fmt"
	"net/http"

	"lemmego.org/auth"
	"lemmego.org/event"
	"github.com/lemmego/lemmego/internal/events"
	"github.com/lemmego/lemmego/internal/inputs"
	"github.com/lemmego/lemmego/internal/models"
	"github.com/lemmego/lemmego/internal/repos"
	{{- end}}
)
{{- if .EnableAuth}}

// errInvalidCredentials answers every failed login — no such account, or the
// wrong password — so the response cannot tell anyone which it was.
var errInvalidCredentials = errors.New("login failed: invalid credentials")
{{- end}}

func ApiRoutes(a app.App) {
	r := a.Router()
	// Routes in this group are named api.ping, api.login …, so a client or a
	// test builds their URLs with c.URL("api.ping") rather than spelling paths.
	apiGroup := r.Group("/api").Name("api.")
	{
		apiGroup.Get("/ping", func(c app.Context) error {
			return app.M{"message": "pong"}
		}).Name("ping")
		{{- if .EnableAuth}}

		apiGroup.Post("/logout", func(c app.Context) error {
			auth.Logout(c)
			return c.JSON(app.M{"message": "Logged out successfully"})
		}).Name("logout")

		// UserAs is the typed accessor: the loader configured in
		// bootstrap/providers.go put a *models.User on the context, so this
		// reads back the application's own type rather than whatever shape
		// the credential happened to have. It is false for a token that
		// authenticates a machine and no user.
		apiGroup.Get("/me", auth.Protected, func(c app.Context) error {
			user, ok := auth.UserAs[*models.User](c)
			if !ok {
				return c.Error(403, fmt.Errorf("this endpoint needs a user, not a client credential"))
			}
			return app.M{"user": user}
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

			return app.M{"user": user, "message": "registration successful"}
		}).Name("register")

		apiGroup.Post("/login", func(c app.Context) error {
			input, err := c.Validate[inputs.LoginInput]()
			if err != nil {
				return err
			}

			// No account and a wrong password get one answer: ForLogin gives
			// auth.Login nil for an email nobody has, and Login spends the
			// same password comparison on it before failing.
			{{- if .EnableGPA}}
			account, err := repos.User().ForLogin(c, input.Email)
			{{- else}}
			account, err := repos.User(a).ForLogin(c, input.Email)
			{{- end}}
			if err != nil {
				return err
			}

			result := auth.Login(c, account, input.Email, input.Password)
			if result.Err != nil {
				return c.Error(http.StatusUnprocessableEntity, errInvalidCredentials)
			}

			return app.M{"message": "login successful", "token": result.JwtToken, "user": account}
		}).Name("login")
		{{- end}}
	}
}
