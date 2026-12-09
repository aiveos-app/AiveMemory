package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/connectors/claudecode"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/pkg/client"
)

type claudeFlags struct {
	project   string
	workspace string
	address   string
	tokenFile string
}

func (f *claudeFlags) add(fs *flag.FlagSet) {
	fs.StringVar(&f.project, "project", "", "authorized AiveMemory project ID")
	fs.StringVar(&f.workspace, "workspace", ".", "Claude Code project workspace")
	fs.StringVar(&f.address, "url", os.Getenv("AIVEMEM_URL"), "AiveMemory URL")
	fs.StringVar(&f.tokenFile, "token-file", os.Getenv("AIVEMEM_TOKEN_FILE"), "project credential file")
}

func (f claudeFlags) token() (string, error) {
	if f.tokenFile != "" {
		return config.ReadTokenFile(f.tokenFile)
	}
	if token := os.Getenv("AIVEMEM_TOKEN"); token != "" {
		return token, nil
	}
	return "", fmt.Errorf("provide a project credential with --token-file or AIVEMEM_TOKEN")
}

func runClaudeConnect(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "claude-code" {
		return fmt.Errorf("usage: aivemem connect claude-code --project ID [--workspace DIRECTORY] [--token-file FILE] [--url URL]")
	}
	fs := flag.NewFlagSet("connect claude-code", flag.ContinueOnError)
	var f claudeFlags
	f.add(fs)
	remove := fs.Bool("remove", false, "remove the AiveMemory hooks from this workspace")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	workspace, err := filepath.Abs(f.workspace)
	if err != nil {
		return err
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return err
	}
	if info, err := os.Stat(workspace); err != nil || !info.IsDir() {
		return fmt.Errorf("Claude Code workspace must be a directory")
	}
	if *remove {
		path, err := claudecode.Configure(workspace, "", nil, true)
		if err != nil {
			return err
		}
		return printJSON(map[string]string{"workspace": workspace, "settings": path, "status": "disabled"})
	}
	if !memory.ValidID(f.project) {
		return fmt.Errorf("--project requires a valid AiveMemory project ID")
	}
	if f.address == "" {
		f.address = config.Defaults().URL()
	}
	if f.tokenFile != "" {
		f.tokenFile, err = filepath.Abs(f.tokenFile)
		if err != nil {
			return err
		}
	}
	token, err := f.token()
	if err != nil {
		return err
	}
	cl, err := client.New(f.address, token)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	profile, err := cl.Profile(ctx)
	if err != nil {
		return err
	}
	if profile.Admin || !slices.Contains(profile.Projects, f.project) ||
		!slices.Contains(profile.Capabilities, "memory:read") || !slices.Contains(profile.Capabilities, "memory:write") {
		return fmt.Errorf("Claude Code requires a non-admin credential with read and write access to the selected project")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	arguments := []string{
		"--aivemem-managed", "--project", f.project, "--workspace", workspace, "--url", f.address,
		"--credential-hash", credentialHash(token),
	}
	if f.tokenFile != "" {
		arguments = append(arguments, "--token-file", f.tokenFile)
	}
	path, err := claudecode.Configure(workspace, executable, arguments, false)
	if err != nil {
		return err
	}
	return printJSON(map[string]string{
		"workspace": workspace, "settings": path, "project_id": f.project, "status": "enabled",
	})
}

func runClaudeHook(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "claude-code" {
		return fmt.Errorf("unsupported hook integration")
	}
	fs := flag.NewFlagSet("hook claude-code", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var f claudeFlags
	f.add(fs)
	fs.Bool("aivemem-managed", false, "installed by an AiveMemory connector")
	expected := fs.String("credential-hash", "", "fingerprint of the authorized project credential")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 || !memory.ValidID(f.project) {
		return nil
	}
	token, err := f.token()
	if err != nil || subtle.ConstantTimeCompare([]byte(credentialHash(token)), []byte(*expected)) != 1 {
		return nil
	}
	cl, err := client.New(f.address, token)
	if err != nil {
		return nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil
	}
	hook := claudecode.Hook{
		Workspace: f.workspace, Project: f.project, Endpoint: f.address,
		CacheDir: filepath.Join(cache, "aivemem", "claude-code"), Client: cl,
	}
	// A hook failure never changes Claude Code's task flow or exposes credentials.
	_ = hook.Run(ctx, os.Stdin, os.Stdout)
	return nil
}

func credentialHash(token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}
