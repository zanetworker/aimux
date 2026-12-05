package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/zanetworker/aimux/internal/controller"
)

// handleActions lists what the System overview's items let the owner do (controller.OverviewActions): the
// same actions aimux findings --fix takes.
func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	writeMachine(w, r, "this machine", s.actionsReader())
}

func (s *Server) actionsReader() func(ctx context.Context) ([]controller.ActionInfo, error) {
	if s.machine.System == nil {
		return nil
	}
	return func(ctx context.Context) ([]controller.ActionInfo, error) {
		return controller.OverviewActions(controller.SystemOverview(s.machine.System(ctx)), s.machine.Actions), nil
	}
}

// actionLimit bounds a preview or an apply: an upgrade waits for the service to answer on its new build.
const actionLimit = 2 * time.Minute

// actionRequest is a POST /api/actions/{id} body: no digest asks for the preview; a digest applies the action
// against that preview, and confirm_undo is the second confirmation an action that cannot be undone needs.
type actionRequest struct {
	Digest      string `json:"digest"`
	ConfirmUndo bool   `json:"confirm_undo"`
}

// handleAction previews one action, or applies it against the preview the owner saw, through
// controller.ApplyAction, the apply aimux findings --fix uses. 404 for an unknown id, 409 for a preview that
// no longer holds, 400 for a missing second confirmation or a bad body, 500 when the action failed.
func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, err error) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
	}
	if s.machine.System == nil {
		fail(http.StatusServiceUnavailable, errors.New("this server was not given a way to read this machine"))
		return
	}
	var req actionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		fail(http.StatusBadRequest, errors.New("the body is not an action request: "+err.Error()))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), actionLimit)
	defer cancel()
	a, err := controller.FindAction(controller.SystemOverview(s.machine.System(ctx)), r.PathValue("id"), s.machine.Actions)
	if err != nil {
		fail(http.StatusNotFound, err)
		return
	}
	if req.Digest == "" {
		p, err := a.Preview(ctx)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error(), "action": a.Info(), "preview": p})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"action": a.Info(), "preview": p})
		return
	}
	out, err := controller.ApplyAction(ctx, a, req.Digest, req.ConfirmUndo, s.machine.LedgerDir, time.Now())
	switch {
	case errors.Is(err, controller.ErrUndoNotConfirmed):
		fail(http.StatusBadRequest, errors.New(err.Error()+": "+a.Undo))
	case errors.Is(err, controller.ErrStalePreview):
		fail(http.StatusConflict, err)
	case err != nil:
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error(), "result": strings.TrimSpace(out)})
	default:
		_ = json.NewEncoder(w).Encode(map[string]string{"result": strings.TrimSpace(out)})
	}
}
