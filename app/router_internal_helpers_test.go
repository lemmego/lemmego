package app

import "net/http"

// mustServe is serveHandler for a test that expects the application to
// serve: a routing table with a problem panics.
func mustServe(a *application) http.Handler {
	h, err := a.serveHandler()
	if err != nil {
		panic(err)
	}
	return h
}

// makeHandlerFunc serves one route that was never frozen, as the tests that
// drive a single route through the dispatcher build it.
func makeHandlerFunc(a *application, rt *Route) http.HandlerFunc {
	rt.chain = rt.buildChain()
	if a.errByType == nil {
		a.errByType = errorHandlersByType(a.errMap)
	}
	return a.routeHandler(rt)
}
