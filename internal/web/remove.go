package web

import (
	"context"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

// Remover removes everything the services hold about the context's user
// and ends all their web sessions. Every part is safe to repeat.
type Remover interface {
	RemoveUserData(ctx context.Context) error
}

const (
	removeFailed = "Not everything could be removed. Nothing breaks by trying again, and trying again finishes the job."
	removeLogin  = "Log in to remove your data."
)

// WithRemover lets a logged-in user remove their data through remover on /remove-my-data.
func (handler *Handler) WithRemover(remover Remover) *Handler {
	handler.remover = remover
	return handler
}

func (handler *Handler) registerRemoval(route func(string, http.Handler)) {
	if handler.remover == nil {
		return
	}
	route("GET /remove-my-data", handler.session(handler.page("remove.html")))
	route("POST /web/me/data/remove", handler.session(http.HandlerFunc(handler.removeData)))
}

// removeData removes the user's data, then drops the session cookie and
// goes to the front page, logged out. On a failure it shows the page again.
func (handler *Handler) removeData(res http.ResponseWriter, req *http.Request) {
	if _, ok := auth.UserFrom(req.Context()); !ok {
		handler.render(res, req, http.StatusUnauthorized, "remove.html", view{Page: "remove", Problem: removeLogin})
		return
	}
	if err := handler.remover.RemoveUserData(req.Context()); err != nil {
		handler.logError(req, err)
		handler.render(res, req, http.StatusServiceUnavailable, "remove.html", view{Page: "remove", Problem: removeFailed})
		return
	}
	http.SetCookie(res, handler.sessions.cookie(sessionCookie, "", "/", -1))
	http.Redirect(res, req, "/", http.StatusSeeOther)
}
