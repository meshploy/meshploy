package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/meshploy/packages/server/middleware"
)

// Every route goes through one of these two before its handler: an id in the
// URL that is not its parent's is a 404 there, so no handler checks it.

func (h *Handler) scopePath(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(c huma.Context, next func(huma.Context)) {
		u := c.URL()
		if err := h.checkPath(c.Context(), u.Path); err != nil {
			status, msg := scopeError(err)
			_ = huma.WriteErr(api, c, status, msg)
			return
		}
		next(c)
	}
}

func (h *Handler) scopeRaw(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No caller, nothing to check: a terminal is public until its ticket is
		// read, and wsUserFromTicket checks its address then; the other public
		// raw routes (webhooks, scripts) name no pair of pathScopes.
		if _, known := middleware.UserFromContext(r.Context()); known && h.refusePath(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// refusePath answers a raw route whose address names what it should not, and
// says so.
func (h *Handler) refusePath(w http.ResponseWriter, r *http.Request) bool {
	err := h.checkPath(r.Context(), r.URL.Path)
	if err != nil {
		status, msg := scopeError(err)
		http.Error(w, msg, status)
	}
	return err != nil
}

// checkPath is CheckPath, unless the handler was built without services, as
// some tests and editions do: then nothing names a row to check.
func (h *Handler) checkPath(ctx context.Context, path string) error {
	if h.svc == nil || h.svc.Permissions == nil {
		return nil
	}
	return h.svc.Permissions.CheckPath(ctx, path)
}

// refusal is err as it is when it already says its status (a 404 for what is
// another organization's), and wrap(msg) otherwise: msg empty is err's text.
func refusal(err error, wrap func(string, ...error) huma.StatusError, msg string) error {
	var se huma.StatusError
	if errors.As(err, &se) {
		return err
	}
	if msg == "" {
		msg = err.Error()
	}
	return wrap(msg)
}

func scopeError(err error) (int, string) {
	var se huma.StatusError
	if errors.As(err, &se) {
		return se.GetStatus(), se.Error()
	}
	return http.StatusInternalServerError, "could not check what this address names"
}
