package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
)

type credential struct {
	hash [32]byte
	p    memory.Principal
}

type Auth struct{ credentials []credential }

var allowedCapabilities = []string{
	"memory:read", "memory:write", "memory:feedback", "projects:read", "events:write", "jobs:read", "jobs:write",
	"learning:reflect", "skills:read", "skills:propose", "skills:evaluate",
}

var agentCapabilities = []string{"memory:read", "memory:write", "memory:feedback", "learning:reflect", "skills:read", "skills:propose"}

func NewAuth(c config.Config) (*Auth, error) {
	a := &Auth{}
	seen := map[string]bool{}
	add := func(source, token string, p memory.Principal) error {
		if !config.ValidToken(token) {
			return fmt.Errorf("%s must contain a bearer token of at least 24 characters", source)
		}
		if !memory.ValidID(p.ID) || !memory.ValidID(p.UserID) || seen[p.ID] {
			return fmt.Errorf("invalid or duplicate principal identity")
		}
		seen[p.ID] = true
		hash := sha256.Sum256([]byte(token))
		for _, entry := range a.credentials {
			if entry.hash == hash {
				return fmt.Errorf("bearer token is assigned to multiple principals")
			}
		}
		a.credentials = append(a.credentials, credential{hash, p})
		return nil
	}
	admin, err := c.AdminToken()
	if err != nil {
		return nil, fmt.Errorf("read administrator credential: %w", err)
	}
	if err := add(c.Auth.AdminTokenEnv, admin, memory.Principal{ID: "admin", UserID: c.Auth.UserID, Admin: true}); err != nil {
		return nil, err
	}
	for _, profile := range c.Auth.Profiles {
		for _, id := range append(append([]string(nil), profile.Projects...), profile.RunnerID, profile.ProviderID, profile.SessionID) {
			if id != "" && !memory.ValidID(id) {
				return nil, fmt.Errorf("invalid scope identifier for profile %q", profile.ID)
			}
		}
		capabilities := profile.Capabilities
		if len(capabilities) == 0 {
			capabilities = agentCapabilities
		}
		for _, capability := range capabilities {
			if !slices.Contains(allowedCapabilities, capability) {
				return nil, fmt.Errorf("unsupported capability %q", capability)
			}
		}
		owner := profile.UserID
		if owner == "" {
			owner = c.Auth.UserID
		}
		if err := add(profile.TokenEnv, os.Getenv(profile.TokenEnv), memory.Principal{
			ID: profile.ID, UserID: owner, Projects: profile.Projects, RunnerID: profile.RunnerID,
			ProviderID: profile.ProviderID, SessionID: profile.SessionID, Capabilities: capabilities,
		}); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *Auth) Authenticate(ctx context.Context, header string, db *store.Store) (memory.Principal, error) {
	prefix, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(prefix, "Bearer") || !config.ValidToken(token) {
		return memory.Principal{}, nil
	}
	hash := sha256.Sum256([]byte(token))
	var p memory.Principal
	for _, entry := range a.credentials {
		if subtle.ConstantTimeCompare(hash[:], entry.hash[:]) == 1 {
			p = entry.p
		}
	}
	if p.ID != "" || !strings.HasPrefix(token, config.ProjectTokenPrefix) || len(token) != len(config.ProjectTokenPrefix)+43 {
		return p, nil
	}
	p, err := db.CredentialPrincipal(ctx, hash)
	if errors.Is(err, memory.ErrNotFound) {
		return memory.Principal{}, nil
	}
	return p, err
}

func agentPrincipal(p memory.Principal) memory.Principal {
	p.Admin = false
	allowed := make([]string, 0, len(p.Capabilities))
	for _, capability := range p.Capabilities {
		if slices.Contains(agentCapabilities, capability) {
			allowed = append(allowed, capability)
		}
	}
	p.Capabilities = allowed
	return p
}

func (a *Auth) AllowsLearning(actor memory.Principal, turn engine.EventInput) bool {
	for _, entry := range a.credentials {
		p := entry.p
		if p.ID == actor.ID && p.UserID == actor.UserID && p.Admin == actor.Admin {
			return p.Can("events:write") && p.Allows(turn.Scope) &&
				(p.RunnerID == "" || p.RunnerID == actor.RunnerID) &&
				(p.ProviderID == "" || p.ProviderID == turn.ProviderID) &&
				(p.SessionID == "" || p.SessionID == turn.SessionID)
		}
	}
	return false
}
