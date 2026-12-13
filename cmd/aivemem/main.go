package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aiveos-app/aivememory/internal/api"
	"github.com/aiveos-app/aivememory/internal/buildinfo"
	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/engine"
	"github.com/aiveos-app/aivememory/internal/memory"
	"github.com/aiveos-app/aivememory/internal/retrieval"
	"github.com/aiveos-app/aivememory/internal/runtime"
	"github.com/aiveos-app/aivememory/internal/store"
	"github.com/aiveos-app/aivememory/pkg/client"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "aivemem <init|configure|serve|connect|mcp|project|credential|learning|capability|status|search|context|show|remember|review|delete|jobs|backup|restore|export|doctor|version> [arguments] [options]")
	fmt.Fprintln(os.Stderr, "Use aivemem <command> --help for command options.")
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		usage()
		return nil
	}
	command := args[0]
	if command == "version" {
		fmt.Println("aivemem " + buildinfo.Version)
		return nil
	}
	if command == "configure" {
		return runConfigure(ctx, args[1:], os.Stdin, os.Stdout)
	}
	if command == "connect" {
		return runClaudeConnect(ctx, args[1:])
	}
	if command == "hook" {
		return runClaudeHook(ctx, args[1:])
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("AIVEMEM_CONFIG"), "TOML configuration file")
	address := fs.String("url", "", "memory service or Hub URL")
	dataDir := fs.String("data-dir", "", "local data directory override")
	tokenFile := fs.String("token-file", "", "read the client token from a private file")
	var (
		query, project, kind, input, output, listen, decision, reason, jobType *string
		name, id, capabilities                                                 *string
		confirm, ifNeeded, ifExists                                            *bool
		revision                                                               *int64
	)
	switch command {
	case "init":
		ifNeeded = fs.Bool("if-needed", false, "reuse an existing configuration file")
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: aivemem init [--config path] [--data-dir path] [--if-needed]")
			fs.PrintDefaults()
		}
	case "project":
		name = fs.String("name", "", "new project display name")
		id = fs.String("id", "", "optional stable project ID")
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: aivemem project list | create --name <name> [--id <id>]")
			fs.PrintDefaults()
		}
	case "credential":
		project = fs.String("project", "", "authorized project ID")
		name = fs.String("name", "", "credential display name")
		capabilities = fs.String("capabilities", "", "comma-separated capabilities")
		output = fs.String("output", "", "write the issued token to a new private file")
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: aivemem credential list | issue --project <id> --name <name> [--capabilities <list>] [--output <file>] | revoke <id>")
			fs.PrintDefaults()
		}
	case "serve":
		listen = fs.String("listen", "", "listen address override (use 0.0.0.0:24810 for all IPv4 interfaces)")
	case "search", "context":
		query = fs.String("query", "", "search query")
		project = fs.String("project", "", "authorized project ID")
	case "capability":
		output = fs.String("output", "", "new Markdown file for a published agent or command")
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: aivemem capability SKILL_ID claude|opencode agent|command --output FILE")
			fs.PrintDefaults()
		}
	case "learning":
		project = fs.String("project", "", "project ID for report, replay, export or import")
		input = fs.String("file", "", "input bundle for import")
		output = fs.String("output", "", "new private bundle file for export")
		fs.Usage = func() {
			fmt.Fprintln(fs.Output(), "Usage: aivemem learning report | clusters | replay | export <memory IDs...> --output file | import --file file --project <id>")
			fs.PrintDefaults()
		}
	case "remember":
		input = fs.String("file", "", "JSON draft file")
	case "review":
		decision = fs.String("decision", "approve", "approve, reject, or promote to user scope")
		reason = fs.String("reason", "", "review reason")
		revision = fs.Int64("revision", 0, "expected revision")
		confirm = fs.Bool("yes", false, "confirm change")
	case "delete":
		revision = fs.Int64("revision", 0, "expected revision")
		confirm = fs.Bool("yes", false, "confirm permanent deletion")
	case "jobs":
		jobType = fs.String("type", "", "job type")
		project = fs.String("project", "", "scope project ID")
		confirm = fs.Bool("yes", false, "confirm enqueue or cancellation")
	case "backup":
		output = fs.String("output", "", "new SQLite snapshot file")
		confirm = fs.Bool("yes", false, "confirm snapshot destination")
		ifExists = fs.Bool("if-exists", false, "snapshot the existing database without migrating it, or skip when absent")
	case "restore":
		input = fs.String("input", "", "SQLite snapshot file with integrity manifest")
		confirm = fs.Bool("yes", false, "confirm restoration to a new database")
	case "export":
		output = fs.String("output", "", "new JSON Lines export file")
		kind = fs.String("kind", "", "scope kind")
		project = fs.String("project", "", "scope project ID")
		confirm = fs.Bool("yes", false, "confirm export destination")
	case "status", "mcp", "show", "doctor":
	default:
		usage()
		return fmt.Errorf("unknown command %q", command)
	}
	flags, positionals, err := splitArgs(fs, args[1:])
	if err != nil {
		return err
	}
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if command == "init" {
		if len(positionals) > 0 {
			return fmt.Errorf("init accepts options only")
		}
		return initialize(*cfgPath, *dataDir, *ifNeeded)
	}
	if *cfgPath == "" {
		*cfgPath, err = localConfigFile(*dataDir, *address)
		if err != nil {
			return err
		}
	}
	c, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if *address != "" {
		c.Client.URL = *address
	}
	if *dataDir != "" {
		c.Server.DataDir = *dataDir
	}
	if listen != nil && *listen != "" {
		c.Server.Listen = *listen
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if command == "serve" {
		r, err := runtime.Open(c, slog.New(slog.NewJSONHandler(os.Stderr, nil)))
		if err != nil {
			return err
		}
		defer r.Store.Close()
		return r.Serve(ctx)
	}
	if command == "backup" || command == "restore" || command == "doctor" {
		if command != "doctor" && !*confirm {
			return fmt.Errorf("use --yes to confirm the requested operation")
		}
		if command == "restore" {
			if *input == "" {
				return fmt.Errorf("--input is required")
			}
			return store.Restore(ctx, *input, c.DBPath())
		}
		if command == "backup" && *ifExists {
			info, err := store.BackupExisting(ctx, c.DBPath(), *output, c.Database.BusyTimeoutMS)
			if err != nil || info == nil {
				return err
			}
			return printJSON(info)
		}
		if command == "doctor" {
			if _, err := os.Stat(c.DBPath()); err != nil {
				return fmt.Errorf("existing database required: %w", err)
			}
		}
		db, err := store.Open(c.DBPath(), store.Options{WAL: c.Database.WAL, BusyTimeoutMS: c.Database.BusyTimeoutMS})
		if err != nil {
			return err
		}
		defer db.Close()
		if command == "backup" {
			if *output == "" {
				return fmt.Errorf("--output is required")
			}
			info, err := db.Backup(ctx, *output)
			if err != nil {
				return err
			}
			return printJSON(info)
		}
		if err := db.Check(ctx); err != nil {
			return err
		}
		return printJSON(map[string]string{"status": "ok", "database": c.DBPath()})
	}
	token, err := clientToken(c, *tokenFile, command != "mcp")
	if err != nil {
		return err
	}
	cl, err := client.New(c.URL(), token)
	if err != nil {
		return err
	}
	if command == "mcp" {
		return api.RunStdio(ctx, cl)
	}
	method, path := http.MethodGet, ""
	var payload any
	switch command {
	case "project":
		return runProject(ctx, cl, positionals, *name, *id)
	case "credential":
		return runCredential(ctx, cl, positionals, *project, *name, *capabilities, *output)
	case "capability":
		if len(positionals) != 3 || !memory.ValidID(positionals[0]) || *output == "" {
			return fmt.Errorf("expected SKILL_ID PROVIDER KIND --output FILE")
		}
		var artifact engine.Capability
		if err := cl.Do(ctx, http.MethodPost, "/v1/skills/"+positionals[0]+"/capability", engine.CapabilityRequest{Provider: positionals[1], Kind: positionals[2]}, &artifact); err != nil {
			return err
		}
		f, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		if _, err = f.WriteString(artifact.Content); err != nil {
			_ = f.Close()
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		return printJSON(map[string]any{"provider_path": artifact.Path, "version": artifact.Version, "digest": artifact.Digest})
	case "learning":
		if !memory.ValidID(*project) || len(positionals) == 0 {
			return fmt.Errorf("learning requires an operation and --project")
		}
		method = http.MethodPost
		path = "/v1/learning/" + positionals[0]
		switch positionals[0] {
		case "report", "clusters", "replay":
			payload = engine.LearningProject{ProjectID: *project}
		case "import":
			var bundle engine.PracticeBundle
			if err := readJSON(*input, &bundle); err != nil {
				return err
			}
			bundle.ProjectID = *project
			payload = bundle
		case "export":
			if *output == "" || len(positionals) < 2 {
				return fmt.Errorf("export requires memory IDs and --output")
			}
			var bundle engine.PracticeBundle
			if err := cl.Do(ctx, method, path, engine.ExportSelection{ProjectID: *project, IDs: positionals[1:]}, &bundle); err != nil {
				return err
			}
			file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			if err := json.NewEncoder(file).Encode(bundle); err != nil {
				_ = file.Close()
				return err
			}
			return file.Close()
		default:
			return fmt.Errorf("unknown learning operation")
		}
	case "status":
		path = "/v1/status"
	case "search", "context":
		q := retrieval.Query{Query: *query}
		if *project != "" {
			q.Scope = memory.Scope{Kind: "project", ProjectID: *project}
		}
		method, path, payload = http.MethodPost, "/v1/"+command, q
	case "show", "review", "delete":
		id, err := oneID(positionals)
		if err != nil {
			return err
		}
		path = "/v1/memories/" + url.PathEscape(id)
		switch command {
		case "review":
			if !*confirm || *revision < 1 || *reason == "" {
				return fmt.Errorf("--yes, --revision and --reason are required")
			}
			review := memory.Review{Version: *revision, Decision: *decision, Reason: *reason}
			if *decision == "promote" {
				review.TargetScope = &memory.Scope{Kind: "user"}
			}
			method, path, payload = http.MethodPost, path+"/review", review
		case "delete":
			if !*confirm || *revision < 1 {
				return fmt.Errorf("--yes and --revision are required")
			}
			method, path = http.MethodDelete, path+"?version="+strconv.FormatInt(*revision, 10)
		}
	case "remember":
		var draft memory.Draft
		if err := readJSON(*input, &draft); err != nil {
			return err
		}
		if draft.Activate {
			return fmt.Errorf("submit a candidate and approve it with the review command")
		}
		method, path, payload = http.MethodPost, "/v1/memories", draft
	case "jobs":
		path = "/v1/jobs"
		if len(positionals) == 0 {
			positionals = []string{"list"}
		}
		switch positionals[0] {
		case "list":
		case "show", "cancel":
			id, err := oneID(positionals[1:])
			if err != nil {
				return err
			}
			path += "/" + url.PathEscape(id)
			if positionals[0] == "cancel" {
				if !*confirm {
					return fmt.Errorf("use --yes to confirm cancellation")
				}
				method, path = http.MethodPost, path+"/cancel"
			}
		case "enqueue":
			if !*confirm || *jobType == "" {
				return fmt.Errorf("--type and --yes are required")
			}
			scope := memory.Scope{Kind: "user"}
			if *project != "" {
				scope = memory.Scope{Kind: "project", ProjectID: *project}
			}
			method, payload = http.MethodPost, engine.JobInput{Scope: scope, Type: *jobType}
		default:
			return fmt.Errorf("jobs accepts list, show, cancel or enqueue")
		}
	case "export":
		if !*confirm || *output == "" {
			return fmt.Errorf("--output and --yes are required")
		}
		var profile memory.Principal
		if err := cl.Do(ctx, http.MethodGet, "/v1/profile", nil, &profile); err != nil {
			return err
		}
		if !profile.Admin {
			return memory.ErrForbidden
		}
		if *project != "" && *kind == "" {
			*kind = "project"
		}
		return export(ctx, cl, *output, *kind, *project)
	}
	return printResponse(ctx, cl, method, path, payload)
}

func splitArgs(fs *flag.FlagSet, args []string) (flags, positionals []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			positionals = append(positionals, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		f := fs.Lookup(name)
		if f == nil || assigned {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 >= len(args) {
			return nil, nil, fmt.Errorf("flag --%s requires a value", name)
		}
		i++
		flags = append(flags, args[i])
	}
	return flags, positionals, nil
}

func oneID(args []string) (string, error) {
	if len(args) != 1 || !memory.ValidID(args[0]) {
		return "", fmt.Errorf("one valid ID is required")
	}
	return args[0], nil
}

func printJSON(value any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	return e.Encode(value)
}

func readJSON(path string, value any) error {
	if path == "" {
		return fmt.Errorf("--file is required")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return fmt.Errorf("regular JSON input file up to 1 MiB required")
	}
	d := json.NewDecoder(io.LimitReader(file, 1<<20+1))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("expected one JSON document")
	}
	return nil
}

func export(ctx context.Context, cl *client.Client, path, kind, project string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	success := false
	defer func() {
		_ = file.Close()
		if !success {
			_ = os.Remove(path)
		}
	}()
	e := json.NewEncoder(file)
	if err := e.Encode(map[string]any{"format": "aivememory-memory-jsonl", "version": 1, "exported_at": time.Now().UTC()}); err != nil {
		return err
	}
	for offset := 0; ; offset += 100 {
		params := url.Values{"kind": {kind}, "project_id": {project}, "offset": {strconv.Itoa(offset)}, "limit": {"100"}}
		var page struct {
			Items []memory.Memory `json:"items"`
		}
		if err := cl.Do(ctx, http.MethodGet, "/v1/memories?"+params.Encode(), nil, &page); err != nil {
			return err
		}
		for _, summary := range page.Items {
			var detail memory.Memory
			if err := cl.Do(ctx, http.MethodGet, "/v1/memories/"+url.PathEscape(summary.ID), nil, &detail); err != nil {
				return err
			}
			if err := e.Encode(detail); err != nil {
				return err
			}
		}
		if len(page.Items) < 100 {
			break
		}
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	success = true
	return nil
}
