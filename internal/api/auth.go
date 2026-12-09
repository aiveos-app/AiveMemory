package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/memory"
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
	add := func(env string, p memory.Principal) error {
		token := os.Getenv(env)
		if len(token) < 24 || len(token) > 512 || strings.ContainsAny(token, " \t\r\n") {
			return fmt.Errorf("%s must contain a bearer token of at least 24 characters", env)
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
	if err := add(c.Auth.AdminTokenEnv, memory.Principal{ID: "admin", UserID: c.Auth.UserID, Admin: true}); err != nil {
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
		if err := add(profile.TokenEnv, memory.Principal{
			ID: profile.ID, UserID: owner, Projects: profile.Projects, RunnerID: profile.RunnerID,
			ProviderID: profile.ProviderID, SessionID: profile.SessionID, Capabilities: capabilities,
		}); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *Auth) Authenticate(header string) (memory.Principal, bool) {
	prefix, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(prefix, "Bearer") || len(token) < 24 || len(token) > 512 {
		return memory.Principal{}, false
	}
	hash := sha256.Sum256([]byte(token))
	var p memory.Principal
	for _, entry := range a.credentials {
		if subtle.ConstantTimeCompare(hash[:], entry.hash[:]) == 1 {
			p = entry.p
		}
	}
	return p, p.ID != ""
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
