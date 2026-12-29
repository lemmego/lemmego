package emailcheck

// disposableMXHosts are mail servers of disposable services whose own domain
// is not on the list, so the list alone cannot recognise a domain they serve.
// With Options.CheckMXHosts, a domain whose MX records point at one of these,
// or at a host under one, is disposable.
//
// A mail server whose domain is on the list — mail.mailinator.com, say —
// needs no entry: the list already covers it.
//
// The entries were chosen by resolving the MX records of every listed domain
// (go run ./internal/gendisposable -mx-candidates 50) and keeping the servers
// that a large number of listed domains share. The number beside each is how
// many listed domains used it when the list was taken at upstream commit
// 5eb01f8 (2026-12-26). Left out on purpose: large mail providers, forwarding
// services, domain-parking mail servers and anything else a real user's
// domain might also use, however many listed domains point at it.
var disposableMXHosts = map[string]struct{}{
	"email.chatgpt.org.uk":  {}, // 2744
	"mail.wallywatts.com":   {}, // 388
	"mail.wabblywabble.com": {}, // 388
	"mail.casadorock.com":   {}, // 255
	"tinyhost.shop":         {}, // 240
	"smtp.oneb.net":         {}, // 136
	"recv-ha1.erinn.biz":    {}, // 84
	"recv-ha2.erinn.biz":    {}, // 84
	"recv-ha3.erinn.biz":    {}, // 84
	"tempmail.tw":           {}, // 77
}
