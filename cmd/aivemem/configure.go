package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aiveos-app/aivememory/internal/config"
	"github.com/aiveos-app/aivememory/internal/model"
	"golang.org/x/term"
)

type configPrompts struct {
	input    *bufio.Reader
	output   io.Writer
	terminal *os.File
}

func (p configPrompts) line(prompt string) (string, error) {
	fmt.Fprint(p.output, prompt)
	line, err := p.input.ReadString('\n')
	if errors.Is(err, io.EOF) && line == "" {
		return "", fmt.Errorf("configuration cancelled")
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (p configPrompts) field(label, current string) (string, error) {
	prompt := label + ": "
	if current != "" {
		prompt = fmt.Sprintf("%s [%s]: ", label, current)
	}
	line, err := p.line(prompt)
	if line == "" {
		line = current
	}
	return line, err
}

func (p configPrompts) secret(prompt string) (string, error) {
	if p.terminal == nil || !term.IsTerminal(int(p.terminal.Fd())) {
		return p.line(prompt)
	}
	fmt.Fprint(p.output, prompt)
	value, err := term.ReadPassword(int(p.terminal.Fd()))
	fmt.Fprintln(p.output)
	return strings.TrimSpace(string(value)), err
}

func runConfigure(ctx context.Context, args []string, input io.Reader, output io.Writer) error {
	fs := flag.NewFlagSet("configure", flag.ContinueOnError)
	fs.SetOutput(output)
	configPath := fs.String("config", os.Getenv("AIVEMEM_CONFIG"), "TOML configuration file")
	fs.Usage = func() {
		fmt.Fprintln(output, "Usage: aivemem configure [llm|embedding|rerank|server|learning|advanced|check] [--config path]")
		fmt.Fprintln(output, "Check makes a test request to the configured LLM.")
		fs.PrintDefaults()
	}
	flags, positionals, err := splitArgs(fs, args)
	if err != nil {
		return err
	}
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if fs.NArg() != 0 || len(positionals) > 1 {
		return fmt.Errorf("expected one configuration section")
	}
	path := *configPath
	if path == "" {
		path, err = config.DefaultFile()
		if err != nil {
			return err
		}
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}

	p := configPrompts{input: bufio.NewReader(input), output: output}
	p.terminal, _ = input.(*os.File)
	if len(positionals) == 1 {
		return configureSection(ctx, p, path, positionals[0])
	}
	fmt.Fprintf(output, "Configuration: %s\n", path)
	sections := []string{"llm", "server", "embedding", "rerank", "learning", "advanced", "check"}
	defaultChoice := "1"
	for {
		fmt.Fprintln(output, "1. LLM\n2. Server\n3. Embedding\n4. Rerank\n5. Learning\n6. Advanced settings\n7. Test LLM connection\n0. Done")
		choice, err := p.field("Choose a section", defaultChoice)
		if err != nil {
			return err
		}
		if choice == "0" {
			return nil
		}
		index, err := strconv.Atoi(choice)
		if err != nil || index < 1 || index > len(sections) {
			return fmt.Errorf("choose a number from 0 to %d", len(sections))
		}
		if err := configureSection(ctx, p, path, sections[index-1]); err != nil {
			return err
		}
		defaultChoice = "0"
	}
}

func configureSection(ctx context.Context, p configPrompts, path, section string) error {
	if section == "check" {
		return checkConfiguredLLM(ctx, path, p.output)
	}
	current, err := config.LoadFile(path)
	create := errors.Is(err, os.ErrNotExist)
	if create {
		current = config.Defaults()
		current.Server.DataDir = filepath.Join(filepath.Dir(path), "data")
	} else if err != nil {
		return err
	}

	var changes map[string]map[string]any
	var key string
	switch section {
	case "llm", "embedding", "rerank":
		changes, key, err = configureModel(p, current, section)
	case "server", "learning":
		changes, err = configureFields(p, current, section)
	case "advanced":
		changes, err = configureFields(p, current, "")
	default:
		return fmt.Errorf("unknown configuration section %q", section)
	}
	if err != nil || len(changes) == 0 {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if create {
		if _, _, err := config.Initialize(path, ""); err != nil {
			return err
		}
	}
	if err := saveConfiguration(path, section, changes, key); err != nil {
		return err
	}
	fmt.Fprintf(p.output, "Saved %s\nRestart AiveMemory to apply the settings.\n", path)
	return nil
}

func configureModel(p configPrompts, current config.Config, section string) (map[string]map[string]any, string, error) {
	endpoint, route := &current.LLM, "/chat/completions"
	switch section {
	case "embedding":
		endpoint, route = &current.Embedding, "/embeddings"
	case "rerank":
		endpoint, route = &current.Rerank, "/rerank"
	}
	enabled, err := p.field("Enable "+section+" (y/n)", "y")
	if err != nil {
		return nil, "", err
	}
	settings := map[string]any{}
	changes := map[string]map[string]any{section: settings}
	switch strings.ToLower(enabled) {
	case "n", "no":
		settings["enabled"] = false
		return changes, "", nil
	case "y", "yes":
		endpoint.Enabled = true
	default:
		return nil, "", fmt.Errorf("enter y or n")
	}
	baseURL, err := p.field("API base URL", endpoint.BaseURL)
	if err != nil {
		return nil, "", err
	}
	baseURL = strings.TrimRight(baseURL, "/")
	baseURL = strings.TrimSuffix(baseURL, route)
	newAddress := baseURL != strings.TrimRight(endpoint.BaseURL, "/")
	endpoint.BaseURL = baseURL
	if parsed, err := url.Parse(baseURL); err == nil {
		host := parsed.Hostname()
		endpoint.AllowRemote = !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback()
	}
	endpoint.Model, err = p.field("Model ID", endpoint.Model)
	if err != nil {
		return nil, "", err
	}
	if section == "embedding" {
		dimension, err := p.field("Vector dimensions", strconv.Itoa(endpoint.Dimension))
		if err != nil {
			return nil, "", err
		}
		endpoint.Dimension, err = strconv.Atoi(dimension)
		if err != nil {
			return nil, "", fmt.Errorf("vector dimensions must be a whole number")
		}
		settings["dimension"] = endpoint.Dimension
	}
	if err := current.Validate(); err != nil {
		return nil, "", err
	}

	keyPrompt := "API key (Enter to keep current, - to clear): "
	if newAddress {
		keyPrompt = "API key for this URL (Enter for no key): "
	}
	key, err := p.secret(keyPrompt)
	if err != nil {
		return nil, "", err
	}
	settings["enabled"] = true
	settings["base_url"] = endpoint.BaseURL
	settings["model"] = endpoint.Model
	settings["allow_remote"] = endpoint.AllowRemote
	if key != "" || newAddress {
		settings["api_key_env"], settings["api_key_file"] = "", ""
	}
	if key == "-" {
		key = ""
	}
	return changes, key, nil
}

func saveConfiguration(path, section string, changes map[string]map[string]any, key string) error {
	if key == "" {
		return config.UpdateFile(path, changes)
	}
	suffix, err := config.NewToken("")
	if err != nil {
		return err
	}
	keyName := ".aivemem-" + section + "-" + suffix + ".key"
	keyPath := filepath.Join(filepath.Dir(path), keyName)
	if err := config.WritePrivateFile(keyPath, []byte(key+"\n")); err != nil {
		return err
	}
	if _, err := (config.Endpoint{APIKeyFile: keyPath}).APIKey(); err != nil {
		_ = os.Remove(keyPath)
		return err
	}
	changes[section]["api_key_file"] = keyPath
	if err := config.UpdateFile(path, changes); err != nil {
		_ = os.Remove(keyPath)
		return err
	}
	return nil
}

func checkConfiguredLLM(ctx context.Context, path string, output io.Writer) error {
	current, err := config.Load(path)
	if err != nil {
		return err
	}
	if err := current.Validate(); err != nil {
		return err
	}
	client, err := model.New(current.LLM)
	if err != nil {
		return err
	}
	if client == nil {
		return fmt.Errorf("LLM is disabled. Run aivemem configure llm first")
	}
	if err := client.Probe(ctx); err != nil {
		return fmt.Errorf("LLM connection test: %w", err)
	}
	fmt.Fprintln(output, "LLM connection passed.")
	return nil
}
