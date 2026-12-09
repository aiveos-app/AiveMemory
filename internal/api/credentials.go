package api

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
	"github.com/gin-gonic/gin"
)

type credentialInput struct {
	ProjectID    string   `json:"project_id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities,omitempty"`
}

func (a *API) issueCredential(c *gin.Context) {
	p := principal(c)
	if !p.Admin {
		fail(c, memory.ErrForbidden)
		return
	}
	in, ok := decode[credentialInput](c)
	if !ok {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if !memory.ValidID(in.ProjectID) || in.Name == "" || len(in.Name) > 120 || strings.ContainsFunc(in.Name, unicode.IsControl) {
		fail(c, fmt.Errorf("%w: valid project ID and credential name required", memory.ErrInvalid))
		return
	}
	if in.Capabilities == nil {
		in.Capabilities = []string{"memory:read", "memory:write", "projects:read"}
	}
	if len(in.Capabilities) == 0 || len(in.Capabilities) > len(allowedCapabilities)+1 {
		fail(c, fmt.Errorf("%w: one or more capabilities required", memory.ErrInvalid))
		return
	}
	slices.Sort(in.Capabilities)
	for i, capability := range in.Capabilities {
		if capability != "memory:verify" && !slices.Contains(allowedCapabilities, capability) ||
			i > 0 && in.Capabilities[i-1] == capability {
			fail(c, fmt.Errorf("%w: invalid or duplicate capability", memory.ErrInvalid))
			return
		}
	}
	token, err := config.NewToken(config.ProjectTokenPrefix)
	if err != nil {
		fail(c, err)
		return
	}
	credential, err := a.Store.IssueCredential(c.Request.Context(), p, store.ProjectCredential{
		ProjectID: in.ProjectID, Name: in.Name, Capabilities: in.Capabilities,
	}, sha256.Sum256([]byte(token)))
	send(c, 201, struct {
		store.ProjectCredential
		Token string `json:"token"`
	}{credential, token}, err)
}

func (a *API) revokeCredential(c *gin.Context) {
	id := c.Param("id")
	if !memory.ValidID(id) {
		fail(c, memory.ErrInvalid)
		return
	}
	if err := a.Store.RevokeCredential(c.Request.Context(), principal(c), id); err != nil {
		fail(c, err)
		return
	}
	c.Status(204)
}
