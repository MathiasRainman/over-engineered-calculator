package web

//go:generate go tool -modfile=../../tools/go.mod moq -out deadletters_mock_test.go . DeadLetters

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
	"github.com/MathiasRainman/over-engineered-calculator/internal/platform/auth"
)

// DeadLetters is the part of the deadletter client the dead-letters page
// uses. The gateway calls it with the user's token; the deadletter service
// checks the role itself on every call (ADR 0011).
type DeadLetters interface {
	ListDeadLettersWithResponse(ctx context.Context, params *deadletterapi.ListDeadLettersParams, reqEditors ...deadletterapi.RequestEditorFn) (*deadletterapi.ListDeadLettersResponse, error)
	ReplayDeadLettersWithResponse(ctx context.Context, body deadletterapi.ReplayDeadLettersJSONRequestBody, reqEditors ...deadletterapi.RequestEditorFn) (*deadletterapi.ReplayDeadLettersResponse, error)
}

const (
	// OperatorRole is the realm role that may see and replay dead letters.
	OperatorRole = "deadletter-operator"
	// deadLetterPage is how many the page shows; a bulk replay takes at most 100.
	deadLetterPage = 50

	deadLettersFailed    = "The dead letters could not be loaded from the deadletter service."
	deadLettersForbidden = "The dead letters need the role " + OperatorRole + "."
)

// WithDeadLetters lets deadletter operators list and replay dead letters
// through source on /dead-letters.
func (handler *Handler) WithDeadLetters(source DeadLetters) *Handler {
	handler.deadLetters = source
	return handler
}

func (handler *Handler) registerDeadLetters(route func(string, http.Handler)) {
	route("GET /dead-letters", handler.session(http.HandlerFunc(handler.deadLettersPage)))
	route("POST /web/dead-letters/replay", handler.session(http.HandlerFunc(handler.replayDeadLetters)))
}

// operator reports whether the request's user may see dead letters.
func operator(req *http.Request) bool {
	user, ok := auth.UserFrom(req.Context())
	return ok && user.HasRole(OperatorRole)
}

// deadLettersView is one page of dead letters, newest first.
type deadLettersView struct {
	Rows   []deadLetterRow
	Cursor string // the page shown; empty for the newest
	Next   string // the next, older page; empty when there is none
	Dead   int    // how many rows can still be replayed
	Notice string // what the last replay did
}

// deadLetterRow is one dead letter's metadata; the payload never reaches the gateway.
type deadLetterRow struct {
	ID, Source, Topic, Type, EventID, Attempts string
	Received, Replayed                         time.Time
	Dead                                       bool
	Outcome                                    string // what the last replay did to it
}

// stamp is how the page prints a time.
func stamp(when time.Time) string { return when.UTC().Format("2006-01-02 15:04:05") + " UTC" }

// ReceivedText and the others format the row's times for the template.
func (row deadLetterRow) ReceivedText() string { return stamp(row.Received) }

// ReceivedISO is the received time for a time element.
func (row deadLetterRow) ReceivedISO() string { return row.Received.UTC().Format(time.RFC3339) }

// ReplayedText is when the row was replayed.
func (row deadLetterRow) ReplayedText() string { return stamp(row.Replayed) }

// outcomeText is what the page says about a result.
var outcomeText = map[deadletterapi.ReplayResultOutcome]string{
	deadletterapi.ReplayResultOutcomeReplayed:        "replayed now",
	deadletterapi.ReplayResultOutcomeAlreadyReplayed: "replayed before",
	deadletterapi.ReplayResultOutcomeNotFound:        "not found",
	deadletterapi.ReplayResultOutcomeFailed:          "failed, try again",
}

func newDeadLettersView(page deadletterapi.DeadLetterPage, cursor string, results []deadletterapi.ReplayResult) *deadLettersView {
	listing := &deadLettersView{Cursor: cursor, Notice: replayNotice(results)}
	if page.NextCursor != nil {
		listing.Next = *page.NextCursor
	}
	outcomes := make(map[string]string, len(results))
	for _, result := range results {
		outcomes[result.Id] = outcomeText[result.Outcome]
	}
	for _, letter := range page.Items {
		row := deadLetterRow{ID: letter.Id, Source: letter.SourceSubscription, Topic: letter.SourceTopic,
			Type: deref(letter.Type), EventID: deref(letter.EventId), Received: letter.ReceivedAt,
			Dead: letter.Status == deadletterapi.DeadLetterStatusDead, Outcome: outcomes[letter.Id]}
		if letter.DeliveryAttempts != nil {
			row.Attempts = fmt.Sprint(*letter.DeliveryAttempts)
		}
		if letter.ReplayedAt != nil {
			row.Replayed = *letter.ReplayedAt
		}
		if row.Dead {
			listing.Dead++
		}
		listing.Rows = append(listing.Rows, row)
	}
	return listing
}

// replayNotice counts the outcomes of a bulk replay in one sentence.
func replayNotice(results []deadletterapi.ReplayResult) string {
	if len(results) == 0 {
		return ""
	}
	counts := map[deadletterapi.ReplayResultOutcome]int{}
	for _, result := range results {
		counts[result.Outcome]++
	}
	parts := []string{fmt.Sprintf("Replayed %d of %d", counts[deadletterapi.ReplayResultOutcomeReplayed], len(results))}
	if count := counts[deadletterapi.ReplayResultOutcomeAlreadyReplayed]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d had been replayed before", count))
	}
	if count := counts[deadletterapi.ReplayResultOutcomeNotFound]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d no longer exist", count))
	}
	if count := counts[deadletterapi.ReplayResultOutcomeFailed]; count > 0 {
		parts = append(parts, fmt.Sprintf("%d failed and can be tried again", count))
	}
	return strings.Join(parts, "; ") + "."
}

func deref(str *string) string {
	if str == nil {
		return ""
	}
	return *str
}

func (handler *Handler) deadLettersPage(res http.ResponseWriter, req *http.Request) {
	if !operator(req) {
		handler.render(res, req, http.StatusForbidden, "deadletters.html", view{Page: "dead-letters", Problem: deadLettersForbidden})
		return
	}
	handler.listDeadLetters(res, req, "deadletters.html", req.URL.Query().Get("cursor"), nil, "", http.StatusOK)
}

// listDeadLetters renders the page at cursor with the results of a replay, or
// with a problem the request had, answered with code.
func (handler *Handler) listDeadLetters(res http.ResponseWriter, req *http.Request, name, cursor string, results []deadletterapi.ReplayResult, issue string, code int) {
	params := &deadletterapi.ListDeadLettersParams{Limit: new(int32(deadLetterPage))}
	if cursor != "" {
		params.Cursor = &cursor
	}
	resp, err := handler.deadLetters.ListDeadLettersWithResponse(req.Context(), params)
	switch {
	case err != nil:
		handler.failDeadLetters(res, req, err, 0, name, deadLettersFailed)
	case resp.JSON200 != nil:
		handler.render(res, req, code, name, view{Page: "dead-letters", Problem: issue, DeadLetters: newDeadLettersView(*resp.JSON200, cursor, results)})
	case resp.ApplicationproblemJSON400 != nil:
		handler.render(res, req, http.StatusBadRequest, name, view{Page: "dead-letters", Problem: "That page of dead letters does not exist; start from the newest."})
	case resp.ApplicationproblemJSON401 != nil, resp.ApplicationproblemJSON403 != nil:
		// The session's token lost the role, or expired, since the page was shown.
		handler.render(res, req, http.StatusForbidden, name, view{Page: "dead-letters", Problem: deadLettersForbidden})
	default:
		handler.failDeadLetters(res, req, fmt.Errorf("deadletter answered %s", resp.Status()), resp.StatusCode(), name, deadLettersFailed)
	}
}

// replayDeadLetters replays the selected dead letters, or every one the
// page showed, in one bulk call, then answers with the same page again, the
// whole page when the request does not come from htmx.
func (handler *Handler) replayDeadLetters(res http.ResponseWriter, req *http.Request) {
	name := "dead-letters-list"
	if req.Header.Get("HX-Request") != "true" {
		name = "deadletters.html"
	}
	if !operator(req) {
		handler.render(res, req, http.StatusForbidden, name, view{Page: "dead-letters", Problem: deadLettersForbidden})
		return
	}
	if err := req.ParseForm(); err != nil {
		handler.render(res, req, http.StatusBadRequest, name, view{Page: "dead-letters", Problem: "The form could not be read."})
		return
	}
	cursor := req.PostForm.Get("cursor")
	ids := req.PostForm["id"]
	if req.PostForm.Get("scope") == "shown" {
		ids = req.PostForm["shown"]
	}
	if len(ids) == 0 || len(ids) > deadLetterPage {
		handler.listDeadLetters(res, req, name, cursor, nil, fmt.Sprintf("Select from 1 to %d dead letters to replay.", deadLetterPage), http.StatusBadRequest)
		return
	}

	resp, err := handler.deadLetters.ReplayDeadLettersWithResponse(req.Context(), deadletterapi.ReplayRequest{Ids: unique(ids)})
	switch {
	case err != nil:
		handler.failDeadLetters(res, req, err, 0, name, "The dead letters could not be replayed: the deadletter service did not answer.")
	case resp.JSON200 != nil:
		handler.listDeadLetters(res, req, name, cursor, resp.JSON200.Results, "", http.StatusOK)
	case resp.ApplicationproblemJSON401 != nil, resp.ApplicationproblemJSON403 != nil:
		handler.render(res, req, http.StatusForbidden, name, view{Page: "dead-letters", Problem: deadLettersForbidden})
	case resp.ApplicationproblemJSON400 != nil:
		handler.render(res, req, http.StatusBadRequest, name, view{Page: "dead-letters", Problem: "The deadletter service refused the list of dead letters."})
	default:
		handler.failDeadLetters(res, req, fmt.Errorf("deadletter answered %s", resp.Status()), resp.StatusCode(), name, "The dead letters could not be replayed.")
	}
}

// unique drops repeated ids, keeping the first of each.
func unique(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// failDeadLetters is fail for the dead-letters page, which keeps its page name.
func (handler *Handler) failDeadLetters(res http.ResponseWriter, req *http.Request, err error, status int, name, msg string) {
	handler.logError(req, err)
	code := http.StatusInternalServerError
	if _, ok := errors.AsType[*url.Error](err); ok || status == http.StatusServiceUnavailable {
		code = http.StatusServiceUnavailable
	}
	handler.render(res, req, code, name, view{Page: "dead-letters", Problem: msg})
}
