// Package aimuxentrance holds the OpenShell provider profile a sandbox uses to reach the model proxy's sandbox
// entrance with Claude Code's own login, embedded so aimux sandbox setup can import it from an installed binary.
package aimuxentrance

import _ "embed"

// ClaudeLoginProfileID is the profile's id, and the name of the provider aimux sandbox setup creates from it.
const ClaudeLoginProfileID = "aimux-claude-login"

// ClaudeLoginProfile is the OpenShell provider profile ClaudeLoginProfileID: Claude Code's setup-token, with no
// endpoints, so the sandbox policy can bind it to the entrance.
//
//go:embed claude-login-profile.yaml
var ClaudeLoginProfile []byte
