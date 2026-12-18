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
	bulkReq   = deadletterapi.ReplayDeadLettersRequestObject
	bulkRes   = deadletterapi.ReplayDeadLettersResponseObject

	unauthorized = deadletterapi.UnauthorizedApplicationProblemPlusJSONResponse
	forbidden    = deadletterapi.ForbiddenApplicationProblemPlusJSONResponse
	invalid      = deadletterapi.ValidationErrorApplicationProblemPlusJSONResponse
)

func (ref *refusal) unauthorized() unauthorized {
	return unauthorized{
		Body:    ref.body,
		Headers: deadletterapi.UnauthorizedResponseHeaders{WWWAuthenticate: new("Bearer")},
	}
}

// list is the refusal as an answer to a list.
func (ref *refusal) list() listRes {
	if ref.status == http.StatusUnauthorized {
		return deadletterapi.ListDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: ref.unauthorized()}
	}
	return deadletterapi.ListDeadLetters403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbidden(ref.body)}
}

// replay is the refusal as an answer to a replay.
func (ref *refusal) replay() replayRes {
	if ref.status == http.StatusUnauthorized {
		return deadletterapi.ReplayDeadLetter401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: ref.unauthorized()}
	}
	return deadletterapi.ReplayDeadLetter403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbidden(ref.body)}
}

// bulk is the refusal as an answer to a bulk replay.
func (ref *refusal) bulk() bulkRes {
	if ref.status == http.StatusUnauthorized {
		return deadletterapi.ReplayDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: ref.unauthorized()}
	}
	return deadletterapi.ReplayDeadLetters403ApplicationProblemPlusJSONResponse{ForbiddenApplicationProblemPlusJSONResponse: forbidden(ref.body)}
}

func invalidBulk(ctx context.Context, detail string) bulkRes {
	return deadletterapi.ReplayDeadLetters400ApplicationProblemPlusJSONResponse{
		ValidationErrorApplicationProblemPlusJSONResponse: invalid(api.NewValidationProblem(ctx, api.FieldError{Field: "ids", Detail: detail})),
	}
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

func removeUnauthorized(ctx context.Context) deadletterapi.RemoveMyDeadLettersResponseObject {
	ref := refusal{http.StatusUnauthorized, api.NewProblem(ctx, http.StatusUnauthorized, "log in to remove your dead letters")}
	return deadletterapi.RemoveMyDeadLetters401ApplicationProblemPlusJSONResponse{UnauthorizedApplicationProblemPlusJSONResponse: ref.unauthorized()}
}
