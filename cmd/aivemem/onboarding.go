package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/store"
	"github.com/aiveos-app/aivememory/pkg/client"
)

func initialize(path, dataDir string, ifNeeded bool) error {
	if path == "" {
		var err error
		path, err = config.DefaultFile()
		if err != nil {
			return err
		}
	}
	if ifNeeded {
		info, err := os.Stat(path)
		switch {
		case err == nil && info.Mode().IsRegular():
			return nil
		case err == nil:
			return fmt.Errorf("configuration must be a regular file: %s", path)
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
	}
	path, dataDir, err := config.Initialize(path, dataDir)
	if err != nil {
		return err
	}
	return printJSON(map[string]string{"config": path, "data_dir": dataDir})
}

func localConfigFile(dataDir, address string) (string, error) {
	// AiveOS and other managed deployments use isolated environment settings.
	if dataDir != "" || address != "" || os.Getenv("AIVEMEM_LISTEN") != "" || os.Getenv("AIVEMEM_DATA_DIR") != "" ||
		os.Getenv("AIVEMEM_ADMIN_TOKEN") != "" || os.Getenv("AIVEMEM_URL") != "" {
		return "", nil
	}
	path, err := config.DefaultFile()
	if err != nil {
		return "", nil // An explicitly configured deployment need not have a user configuration directory.
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return path, nil
}

func clientToken(c config.Config, tokenFile string, allowAdmin bool) (string, error) {
	if tokenFile != "" {
		return config.ReadTokenFile(tokenFile)
	}
	if token := os.Getenv(c.Client.TokenEnv); token != "" {
		return token, nil
	}
	if tokenFile := os.Getenv("AIVEMEM_TOKEN_FILE"); tokenFile != "" {
		return config.ReadTokenFile(tokenFile)
	}
	if !allowAdmin {
		return "", nil
	}
	if token := os.Getenv(c.Auth.AdminTokenEnv); token != "" {
		return token, nil
	}
	// Only send the locally provisioned administrator credential to its own endpoint.
	if c.Auth.AdminTokenFile == "" || c.URL() != "http://"+c.Server.Listen {
		return "", nil
	}
	return config.ReadTokenFile(c.Auth.AdminTokenFile)
}

func runProject(ctx context.Context, cl *client.Client, args []string, name, id string) error {
	if len(args) == 0 || len(args) == 1 && args[0] == "list" {
		return printResponse(ctx, cl, http.MethodGet, "/v1/projects", nil)
	}
	if len(args) != 1 || args[0] != "create" || strings.TrimSpace(name) == "" {
		return fmt.Errorf("use project list or project create --name <name> [--id <id>]")
	}
	return printResponse(ctx, cl, http.MethodPost, "/v1/projects", struct {
		ID   string `json:"id,omitempty"`
		Name string `json:"name"`
	}{id, name})
}

func runCredential(ctx context.Context, cl *client.Client, args []string, project, name, capabilities, output string) error {
	if len(args) == 0 || len(args) == 1 && args[0] == "list" {
		return printResponse(ctx, cl, http.MethodGet, "/v1/credentials", nil)
	}
	switch args[0] {
	case "issue":
		if len(args) != 1 || !memory.ValidID(project) || strings.TrimSpace(name) == "" {
			return fmt.Errorf("credential issue requires --project <id> and --name <name>")
		}
		return issueCredential(ctx, cl, project, name, capabilities, output)
	case "revoke":
		id, err := oneID(args[1:])
		if err != nil {
			return err
		}
		return printResponse(ctx, cl, http.MethodDelete, "/v1/credentials/"+url.PathEscape(id), nil)
	default:
		return fmt.Errorf("credential accepts list, issue or revoke")
	}
}

func issueCredential(ctx context.Context, cl *client.Client, project, name, capabilities, output string) error {
	var list []string
	if capabilities != "" {
		list = strings.Split(capabilities, ",")
		for i := range list {
			list[i] = strings.TrimSpace(list[i])
		}
	}
	if output != "" {
		var err error
		output, err = filepath.Abs(output)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("credential output already exists: %s", output)
		}
	}
	var issued struct {
		store.ProjectCredential
		Token     string `json:"token,omitempty"`
		TokenFile string `json:"token_file,omitempty"`
	}
	if err := cl.Do(ctx, http.MethodPost, "/v1/credentials", struct {
		ProjectID    string   `json:"project_id"`
		Name         string   `json:"name"`
		Capabilities []string `json:"capabilities,omitempty"`
	}{project, name, list}, &issued); err != nil {
		return err
	}
	if !memory.ValidID(issued.ID) || !config.ValidToken(issued.Token) {
		return fmt.Errorf("memory service returned an invalid project credential")
	}
	if output != "" {
		if err := config.WritePrivateFile(output, []byte(issued.Token+"\n")); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if revokeErr := cl.Do(cleanup, http.MethodDelete, "/v1/credentials/"+url.PathEscape(issued.ID), nil, nil); revokeErr != nil {
				return errors.Join(err, fmt.Errorf("revoke credential %s: %w", issued.ID, revokeErr))
			}
			return err
		}
		issued.Token = ""
		issued.TokenFile = output
	}
	return printJSON(issued)
}

func printResponse(ctx context.Context, cl *client.Client, method, path string, payload any) error {
	var response json.RawMessage
	if err := cl.Do(ctx, method, path, payload, &response); err != nil {
		return err
	}
	if len(response) == 0 {
		return nil
	}
	return printJSON(response)
}
