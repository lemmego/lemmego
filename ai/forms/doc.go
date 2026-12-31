// Package forms lets an agent ask a person for details with a form that the
// server built, stored and will accept exactly once.
//
// A model can be steered by anything it reads, so a form it asks for is
// checked as untrusted input, and what a client shows is never the model's
// own markup:
//
//   - every form is a row this package created; a client draws one only
//     from the parts.Form a tool appended to the reply;
//   - the field kinds are a closed set — text, textarea, email, phone, url,
//     number, date, select, radio, checkbox — with no password, secret,
//     card, file or hidden kind;
//   - no field has a default value, and a label, option, title or purpose
//     that writes in an address or a link is refused, so a form cannot tell
//     someone what to answer ("confirm your email is ...");
//   - DefaultDenyWords — password, one-time code, card number, IBAN and the
//     rest — are refused in every key, label, option, title and purpose,
//     read through Normalise so spacing, case, accents, fullwidth letters,
//     look-alikes and digits for letters do not slip past; Policy adds an
//     application's own words and a DenyLabel hook, and a Catalogue limits
//     a form to the application's own fields;
//   - a submission names the form's scope, conversation and visitor, and the
//     one-time token the part carried, of which only a hash is stored; it is
//     read strictly against the stored schema and written by one UPDATE that
//     succeeds only while the form is pending and unexpired, so it is
//     accepted once;
//   - the answers are encrypted at rest with lemmego.org/encryption.
//
// What stays the application's: saying in the form's frame that it will
// never ask for a password, choosing the deny words for its languages, the
// rate limits on the submit endpoint, and deciding who may read Answers.
//
// The table is the application's, created in a migration from
// SchemaStatements:
//
//	var _ = migration.Add("20270101000000_create_ai_forms",
//		migration.SQLFor(forms.SchemaStatements),
//		migration.SQL("DROP TABLE ai_forms"),
//	)
//
// Then a store, and the tool an agent is given:
//
//	store, err := forms.New(conn, forms.WithLimits(forms.Limits{MaxPending: 1, MaxPerHour: 3}))
//	tool, err := forms.RequestTool(forms.ToolConfig{
//		Store: store,
//		Binding: func(ctx context.Context) (forms.Binding, error) {
//			chat := chatFrom(ctx) // the application's own, authenticated
//			return forms.Binding{Scope: chat.TenantID, Bind: chat.ID, Visitor: chat.VisitorToken}, nil
//		},
//	})
//
// The reply's ai.Response.Parts carries the form; the submit endpoint calls
// Store.Submit with the binding it authenticated, and the agent's next turn
// reads the answers as data.
package forms
