package app

// Process-wide defaults.
//
// Several packages keep a process-wide instance their package-level
// functions fall back to — cache.Put, mail.Send, notify.Send, the queue's
// Dispatch, observe.Wrap, i18n.FromContext, gpa.MustGet — and slog has its
// default logger. A provider installs its application's instance there at
// boot, which is right for a process that runs one application.
//
// A test binary runs many, in parallel. Every one of those package-level
// functions resolves the application on its context first (app.FromContext,
// then that application's own instance from its container), so code that
// passes a request's, a job's or apptest's context reaches its own
// application whatever the defaults say. The defaults only answer a call
// whose context carries no application — and with several applications in a
// process there is no right answer to that call. So an application that
// shares its process does not replace a default another one installed.

// WithSharedProcess marks the application as one of several in its process,
// as each apptest.App is. Its providers then install a process-wide default
// only when none is installed (and remove it at shutdown only if it is still
// theirs), and the logger provider leaves slog's default alone; package-level
// functions given a context carrying the application are unaffected.
//
// A process that runs one application does not need it.
func WithSharedProcess() OptFunc {
	return func(opts *Options) { opts.sharedProcess = true }
}

// SharesProcess reports whether a was configured WithSharedProcess, for a
// provider deciding whether to install a process-wide default.
func SharesProcess(a App) bool {
	if pc, ok := a.(*ProviderContext); ok {
		a = pc.App
	}
	impl, ok := a.(*application)
	return ok && impl.options != nil && impl.options.sharedProcess
}
