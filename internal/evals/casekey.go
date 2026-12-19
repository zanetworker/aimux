// Package evals holds the eval engine's contracts: the records the owner's corrections become (corrections,
// exclusions, fixes, failure types) and the rules every reader applies to them. The design is
// research/wiki/agentic-evals/my-eval-loop/aimux-eval-engine-design.md, reconciled with the main design in
// docs/superpowers/specs/2026-12-19-evals-reconcile.md. Every file is JSON Lines, append-only: a change is a new
// line, never an edit.
package evals

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// CaseKey is a case's identity: the session, the turn whose answer was corrected, and the ordinal of the
// correction within that turn. It comes from ids only, so rewording or clipping the correction never changes it; it
// is computed once, when the correction is detected, and stored. Readers take it from the record and never
// recompute it.
func CaseKey(sessionID, turnID string, ordinal int) string {
	return shortHash(sessionID + "\n" + turnID + "\n" + strconv.Itoa(ordinal))
}

// LegacyKey is continuous learning's key for a case (cl_regression.py case_key): built from the session, the
// request and the correction's text. Migration stores it as legacy_key, computed from the full, unclipped text, so
// continuous learning's exclusions and regression history keep finding their cases.
func LegacyKey(sessionID, userPrompt, correction string) string {
	return shortHash(sessionID + "\n" + userPrompt + "\n" + correction)
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}
