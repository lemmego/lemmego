package plugins

import (
	"lemmego.org/app"
	"lemmego.org/broadcast"
	broadcastprovider "lemmego.org/broadcast/provider"
)

// Broadcast mounts the realtime endpoints: SSE and WebSocket, both.
//
// After auth, because a private channel is authorised against the signed-in
// user and the auth service has to be registered before a subscriber
// arrives.
//
// **The origin allowlist is never empty, and that is a security property
// rather than a configuration style.** A WebSocket is not subject to CORS:
// without an allowlist, any page on the internet could open an authenticated
// connection carrying the reader's cookies and receive everything on their
// channels. It is APP_URL unless BROADCAST_ALLOWED_ORIGINS names the origins
// this application is actually served from.
//
// The bus is BROADCAST_BUS: memory for one process, redis (with
// BROADCAST_REDIS_PREFIX) for more than one. An unreachable Redis fails the
// boot rather than falling back, because a fallback passes staging — where
// there is one replica and every subscriber is local — and then delivers half
// the events in production.
func Broadcast() app.Provider {
	p := &broadcastprovider.Provider{

		Config: broadcast.Config{
			// Opted into, because a channel without the "private-" prefix is
			// refused by default — "an unauthenticated megaphone is a
			// decision, not a default". The demo channel below is public, so
			// this is what makes it reachable.
			//
			// Turn it off once every channel in the application is private,
			// which is the usual end state: private-user.<me> needs no
			// configuration at all and is what notify publishes to.
			AllowPublic: true,
		},

		// A fallback for an api that does not dispatch its own shutdown
		// event before http.Server.Shutdown. These connections are
		// long-lived by construction, so a provider that does not close them
		// hangs the process on every graceful stop. signal.Notify
		// multicasts, so this steals nothing from the application's own
		// handler.
		DrainOnSignal: true,
	}

	// A channel pattern is a rule about who may subscribe, and it is checked
	// on connect *and* again on every subscribe — a connection that can add
	// channels later must not be authorised once at the start.
	//
	// private-user.{subject} is registered by the provider itself, using the
	// signed-in user's own id as the subject, so a reader can only ever
	// subscribe to their own. This one is the public counterpart: no rule to
	// apply, because there is nothing to protect — and it needs AllowPublic
	// above, which is the knob worth knowing about before wondering why a
	// subscribe answers 403.
	//
	// A name that does not match any registered rule is refused the same way
	// as one that is not yours, deliberately: a difference between "no such
	// channel" and "not for you" is a channel-enumeration oracle.
	p.Channel("demo", func(c app.Context, params broadcastprovider.Params) error {
		return nil
	})

	// A presence channel also says who is on it: the rule returns the
	// member every subscriber sees, the signed-in user when the ID is left
	// empty, and the client's usePresence lists them as they come and go
	// (two tabs are one member):
	//
	//	p.Presence("presence-room.{id}", func(c app.Context, params broadcastprovider.Params) (broadcast.Member, error) {
	//	    user, ok := auth.UserAs[*models.User](c)
	//	    if !ok {
	//	        return broadcast.Member{}, broadcast.ErrUnauthenticated
	//	    }
	//	    return broadcast.Member{Info: app.M{"name": user.Name}}, nil
	//	})

	return p
}
