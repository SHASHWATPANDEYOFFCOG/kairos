package auth

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// Scope limits what an API key may call (mirrors kairos.v1.ApiKeyScope).
type Scope string

const (
	ScopeFull   Scope = "full"
	ScopeWorker Scope = "worker"
	ScopeIngest Scope = "ingest"
)

var scopePrefix = map[Scope]string{ScopeFull: "kr_live_", ScopeWorker: "kr_wkr_", ScopeIngest: "kr_ing_"}

// NewAPIKey generates a key of the form
//
//	kr_live_<8 hex id>_<64 hex secret>
//
// The part before the last underscore ("kr_live_9d2e1a7c") is the visible
// Prefix: stored in clear, unique, used to find the row and shown in the UI
// and logs. The full key is shown once; only its argon2id hash is stored.
func NewAPIKey(scope Scope) (full, prefix string, err error) {
	sp, ok := scopePrefix[scope]
	if !ok {
		return "", "", fmt.Errorf("auth: unknown scope %q", scope)
	}
	id := make([]byte, 4)
	secret := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		return "", "", err
	}
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	prefix = sp + hex.EncodeToString(id)
	return prefix + "_" + hex.EncodeToString(secret), prefix, nil
}

// ParseAPIKey splits a presented key into its prefix and scope without
// verifying it. Callers look up the row by prefix, then call Verify.
func ParseAPIKey(full string) (prefix string, scope Scope, err error) {
	for s, sp := range scopePrefix {
		if !strings.HasPrefix(full, sp) {
			continue
		}
		rest := full[len(sp):]
		id, secret, ok := strings.Cut(rest, "_")
		if !ok || len(id) != 8 || len(secret) != 64 || !isHex(id) || !isHex(secret) {
			return "", "", fmt.Errorf("auth: malformed API key")
		}
		return sp + id, s, nil
	}
	return "", "", fmt.Errorf("auth: not a Kairos API key")
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

// ScopeAllows reports whether a key scope may call an RPC procedure
// ("/kairos.v1.WorkerService/Poll"). Worker keys reach only WorkerService;
// ingest keys only KnowledgeService.UpsertDocument.
func ScopeAllows(s Scope, procedure string) bool {
	switch s {
	case ScopeFull:
		return true
	case ScopeWorker:
		// Workers also discover nodes (architecture §5: the SDK calls ListNodes every 10 s).
		return strings.HasPrefix(procedure, "/kairos.v1.WorkerService/") || procedure == "/kairos.v1.ClusterService/ListNodes"
	case ScopeIngest:
		return procedure == "/kairos.v1.KnowledgeService/UpsertDocument"
	}
	return false
}
