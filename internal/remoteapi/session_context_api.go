package remoteapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/profilerun"
	"github.com/zanetworker/aimux/internal/sessioncontext"
)

// catalogsPerMinute caps each client's session catalog calls.
const catalogsPerMinute = 30

// defaultCatalogLimit is the catalog's size without ?limit.
const defaultCatalogLimit = 20

// attachmentRequest is `attachment` on a question: a typed reference to
// one of the owner's shared sessions, from the catalog. It travels beside
// the question text, never in it.
type attachmentRequest struct {
	Type string `json:"type"` // "session"
	Ref  string `json:"ref"`
}

var attachmentRefPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

var errBadAttachment = errors.New(`attachment must be {"type":"session","ref":"<catalog ref>"}`)

// checkAttachment answers a malformed attachment with 400 bad_request (and
// false); none passes.
func checkAttachment(w http.ResponseWriter, att *attachmentRequest) bool {
	if att == nil || att.Type == "session" && attachmentRefPattern.MatchString(att.Ref) {
		return true
	}
	writeError(w, http.StatusBadRequest, "bad_request", errBadAttachment)
	return false
}

// attachClient is the client allowed to attach sessions on r: the one the
// local socket fixed (LocalHandler, never anything the request carries),
// when its scope has session_context and the service is configured.
func (a *API) attachClient(r *http.Request) (string, bool) {
	client, ok := r.Context().Value(localClientKey{}).(string)
	if !ok || client == "" || a.SessionContext == nil {
		return "", false
	}
	return client, a.Scopes.Clients[client].SessionContext
}

// refuseAttach answers 403 attachment_not_allowed.
func refuseAttach(w http.ResponseWriter) {
	writeError(w, http.StatusForbidden, errcode.AttachmentNotAllowed, errors.New(errcode.Message(errcode.AttachmentNotAllowed)))
}

// sessionCatalog is GET /v1/session-context/catalog: the owner's shared
// sessions as opaque references (sessioncontext.Entry), newest first, or
// those a keyword search (?q) finds among them; ?limit at most
// sessioncontext.MaxCatalog. Rate-limited per client.
func (a *API) sessionCatalog(w http.ResponseWriter, r *http.Request) {
	client, ok := a.attachClient(r)
	if !ok {
		refuseAttach(w)
		return
	}
	limit, err := intParam(r, "limit", defaultCatalogLimit, sessioncontext.MaxCatalog)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err)
		return
	}
	if wait, ok := a.catalogCalls.admit(client, a.now(), catalogsPerMinute); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		writeError(w, http.StatusTooManyRequests, "client_limit", errors.New("too many catalog requests; try again shortly"))
		return
	}
	entries, err := a.SessionContext.Catalog(r.Context(), client, r.URL.Query().Get("q"), limit)
	if err != nil {
		a.logf("session catalog: %v", err)
		writeError(w, http.StatusInternalServerError, "internal", errors.New("the shared sessions could not be read on the Mac"))
		return
	}
	writeJSON(w, http.StatusOK, SessionCatalog{Entries: entries})
}

var errAttachNotRecorded = errors.New("the attachment could not be recorded on the Mac; see the aimux remote serve log")

// SessionCatalog is GET /v1/session-context/catalog.
type SessionCatalog struct {
	Entries []sessioncontext.Entry `json:"entries"`
}

// attachmentAllowed checks an attachment before anything starts: the
// caller's capability, then that the turn runs in the tool-free page
// engine (runs acp). It answers the request (and false) when refused.
func (a *API) attachmentAllowed(w http.ResponseWriter, r *http.Request, runs string) bool {
	if _, ok := a.attachClient(r); !ok {
		refuseAttach(w)
		return false
	}
	if runs != "acp" {
		writeError(w, http.StatusBadRequest, errcode.AttachmentMode, errors.New(errcode.Message(errcode.AttachmentMode)))
		return false
	}
	return true
}

// attach resolves and extracts an allowed attachment for client.
func (a *API) attach(ctx context.Context, client string, att *attachmentRequest) (*profilerun.SessionAttachment, error) {
	got, err := a.SessionContext.Attach(ctx, att.Ref, client)
	if err != nil {
		return nil, err
	}
	return &profilerun.SessionAttachment{Label: got.Label, Project: got.Project, Text: got.Text}, nil
}

// sessionRuns is the Manifest.Runs of a recorded profile session's
// profile; "" for any other session or when the profiles cannot be read.
// The caller checks the session is the client's own first.
func (a *API) sessionRuns(session string) string {
	if a.ProfileSessions == nil || a.Profiles == nil {
		return ""
	}
	m, ok := a.ProfileSessions.Get(session)
	if !ok {
		return ""
	}
	all, err := a.Profiles()
	if err != nil {
		return ""
	}
	return all[m.Profile].Runs
}

// profileMeta is a session's recorded profile Meta, if any.
func (a *API) profileMeta(session string) (profilerun.Meta, bool) {
	if a.ProfileSessions == nil {
		return profilerun.Meta{}, false
	}
	return a.ProfileSessions.Get(session)
}

// markAttachedFor is the broker's Admitted step for a turn with att: it
// records on session that its conversation has an attached session
// (Meta.Attached) once the broker admits the turn and before the engine
// gets it, so a retried key or a busy session never marks a clean
// conversation. A flag that cannot be recorded refuses the turn: without
// it the conversation could reach another mode. Nil for no attachment.
func (a *API) markAttachedFor(session string, att *profilerun.SessionAttachment) func() error {
	if att == nil {
		return nil
	}
	return func() error {
		if err := a.ProfileSessions.MarkAttached(session); err != nil {
			a.logf("attachment on %s: not recorded, so the turn is refused: %v", session, err)
			return errAttachNotRecorded // the cause names local paths: it stays in the log
		}
		return nil
	}
}
