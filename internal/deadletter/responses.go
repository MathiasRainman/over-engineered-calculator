package deadletter

import (
	"context"
	"net/http"

	"github.com/MathiasRainman/over-engineered-calculator/api"
	"github.com/MathiasRainman/over-engineered-calculator/api/deadletterapi"
)

// Short names for the generated request and response types. The generated
// names of single responses are used in this file only.
type (
	listReq   = deadletterapi.ListDeadLettersRequestObject
	listRes   = deadletterapi.ListDeadLettersResponseObject
	replayReq = deadletterapi.ReplayDeadLetterRequestObject
	replayRes = deadletterapi.ReplayDeadLetterResponseObject

	unauthorized = deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse
	forbidden    = deadletterapi.ForbiddenApplicationProblemPlusJSONResponse
	invalid      = deadletterapi.ValidationErrorApplicationProblemPlusJSONResponse
)

func (r *refusal) unauthorized() unauthorized {
	return unauthorized{
		Body:    r.body,
		Headers: deadletterapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
	}
}

// list is the refusal as an answer to a list.
func (r *refusal) list() listRes {
	if r.status == http.StatusUnauthorized {
		return deadletterapi.ListDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: r.unauthorized()}
	}
	return deadletterapi.ListDeadLetters403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbidden(r.body)}
}

// replay is the refusal as an answer to a replay.
func (r *refusal) replay() replayRes {
	if r.status == http.StatusUnauthorized {
		return deadletterapi.ReplayDeadLetter401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: r.unauthorized()}
	}
	return deadletterapi.ReplayDeadLetter403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbidden(r.body)}
}

func invalidParam(ctx context.Context, field, detail string) listRes {
	return deadletterapi.ListDeadLetters400ApplicationProblemPlusJSONResponse{
		ValidationErrorApplicationProblemPlusJSONResponse: invalid(api.NewValidationProblem(ctx, api.FieldError{Field: field, Detail: detail})),
	}
}

func replayNotFound(ctx context.Context) replayRes {
	return deadletterapi.ReplayDeadLetter404ApplicationProblemPlusJSONResponse(
		api.NewProblem(ctx, http.StatusNotFound, errNotFound.Error()))
}

func replayConflict(ctx context.Context) replayRes {
	return deadletterapi.ReplayDeadLetter409ApplicationProblemPlusJSONResponse(
		api.NewProblem(ctx, http.StatusConflict, errReplayed.Error()+"; a message that failed again is a new dead letter"))
}

func notReady(ctx context.Context, detail string) deadletterapi.GetReadyzResponseObject {
	return deadletterapi.GetReadyz503ApplicationProblemPlusJSONResponse(
		api.NewProblem(ctx, http.StatusServiceUnavailable, detail))
}
