package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type Config struct {
	Server struct {
		Listen          string `toml:"listen"`
		DataDir         string `toml:"data_dir"`
		MaxRequestBytes int64  `toml:"max_request_bytes"`
	} `toml:"server"`
	Database struct {
		File          string `toml:"file"`
		WAL           bool   `toml:"wal"`
		BusyTimeoutMS int    `toml:"busy_timeout_ms"`
	} `toml:"database"`
	Retrieval struct {
		TopK               int `toml:"top_k"`
		CandidateLimit     int `toml:"candidate_limit"`
		RRFK               int `toml:"rrf_k"`
		ContextTokenBudget int `toml:"context_token_budget"`
		QueryTimeoutMS     int `toml:"query_timeout_ms"`
		VectorScanLimit    int `toml:"vector_scan_limit"`
	} `toml:"retrieval"`
	Embedding Endpoint `toml:"embedding"`
	LLM       Endpoint `toml:"llm"`
	Rerank    Endpoint `toml:"rerank"`
	Learning  struct {
		Enabled         bool `toml:"enabled"`
		RequireEvidence bool `toml:"require_evidence"`
		MaxInputTokens  int  `toml:"max_input_tokens"`
	} `toml:"learning"`
	Maintenance struct {
		Enabled           bool `toml:"enabled"`
		IntervalHours     int  `toml:"interval_hours"`
		MaxMemoriesPerRun int  `toml:"max_memories_per_run"`
	} `toml:"maintenance"`
	Skills struct {
		CandidateGeneration bool `toml:"candidate_generation"`
		RequireReview       bool `toml:"require_review"`
		AutoInstall         bool `toml:"auto_install"`
	} `toml:"skills"`
	Jobs struct {
		Workers    int `toml:"workers"`
		QueueLimit int `toml:"queue_limit"`
	} `toml:"jobs"`
	Auth struct {
		AdminTokenEnv  string    `toml:"admin_token_env"`
		AdminTokenFile string    `toml:"admin_token_file"`
		UserID         string    `toml:"user_id"`
		Profiles       []Profile `toml:"profiles"`
	} `toml:"auth"`
	Client struct {
		URL      string `toml:"url"`
		TokenEnv string `toml:"token_env"`
	} `toml:"client"`
}

type Endpoint struct {
	Enabled        bool   `toml:"enabled"`
	Provider       string `toml:"provider"`
	BaseURL        string `toml:"base_url"`
	Model          string `toml:"model"`
	Revision       string `toml:"revision"`
	Quantization   string `toml:"quantization"`
	Pooling        string `toml:"pooling"`
	Dimension      int    `toml:"dimension"`
	BatchSize      int    `toml:"batch_size"`
	TimeoutMS      int    `toml:"timeout_ms"`
	APIKeyEnv      string `toml:"api_key_env"`
	APIKeyFile     string `toml:"api_key_file"`
	AllowRemote    bool   `toml:"allow_remote"`
	QueryPrefix    string `toml:"query_prefix"`
	DocumentPrefix string `toml:"document_prefix"`
	MaxRunes       int    `toml:"max_runes"`
}

type Profile struct {
	ID           string   `toml:"id"`
	TokenEnv     string   `toml:"token_env"`
	UserID       string   `toml:"user_id"`
	Projects     []string `toml:"projects"`
	RunnerID     string   `toml:"runner_id"`
	ProviderID   string   `toml:"provider_id"`
	SessionID    string   `toml:"session_id"`
	Capabilities []string `toml:"capabilities"`
}

func Defaults() Config {
	var c Config
	c.Server.Listen = "127.0.0.1:24810"
	c.Server.DataDir = "./aivememory-data"
	c.Server.MaxRequestBytes = 1048576
	c.Database.File, c.Database.WAL, c.Database.BusyTimeoutMS = "memory.db", true, 5000
	c.Retrieval.TopK, c.Retrieval.CandidateLimit, c.Retrieval.RRFK = 12, 100, 60
	c.Retrieval.ContextTokenBudget, c.Retrieval.QueryTimeoutMS, c.Retrieval.VectorScanLimit = 1800, 1500, 100000
	c.Embedding = Endpoint{Provider: "openai-compatible", BaseURL: "http://127.0.0.1:8080/v1", Model: "qwen3-embedding-0.6b", Pooling: "last-token", Dimension: 512, BatchSize: 16, TimeoutMS: 20000, APIKeyEnv: "AIVEMEM_EMBEDDING_API_KEY", MaxRunes: 4000}
	c.LLM = Endpoint{Provider: "openai-compatible", BaseURL: "http://127.0.0.1:8081/v1", TimeoutMS: 60000, APIKeyEnv: "AIVEMEM_LLM_API_KEY", MaxRunes: 24000}
	c.Rerank = Endpoint{Provider: "http", BaseURL: "http://127.0.0.1:8082/v1", TimeoutMS: 1000, APIKeyEnv: "AIVEMEM_RERANK_API_KEY", MaxRunes: 4000}
	c.Learning.Enabled, c.Learning.RequireEvidence, c.Learning.MaxInputTokens = true, true, 8000
	c.Maintenance.Enabled, c.Maintenance.IntervalHours, c.Maintenance.MaxMemoriesPerRun = true, 24, 200
	c.Skills.CandidateGeneration, c.Skills.RequireReview = true, true
	c.Jobs.Workers, c.Jobs.QueueLimit = 2, 1000
	c.Auth.AdminTokenEnv, c.Auth.UserID = "AIVEMEM_ADMIN_TOKEN", "local"
	c.Client.TokenEnv = "AIVEMEM_TOKEN"
	return c
}

// LoadFile reads the TOML settings over the built-in defaults.
func LoadFile(path string) (Config, error) {
	c := Defaults()
	if path == "" {
		return c, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer file.Close()
	err = toml.NewDecoder(file).DisallowUnknownFields().Decode(&c)
	return c, err
}

func Load(path string) (Config, error) {
	c, err := LoadFile(path)
	if err != nil {
		return c, err
	}
	for _, filename := range []*string{&c.Auth.AdminTokenFile, &c.Embedding.APIKeyFile, &c.LLM.APIKeyFile, &c.Rerank.APIKeyFile} {
		if *filename != "" && !filepath.IsAbs(*filename) {
			*filename = filepath.Join(filepath.Dir(path), *filename)
		}
	}
	for name, target := range map[string]*string{
		"AIVEMEM_LISTEN": &c.Server.Listen, "AIVEMEM_DATA_DIR": &c.Server.DataDir, "AIVEMEM_URL": &c.Client.URL,
	} {
		if v, ok := os.LookupEnv(name); ok {
			*target = v
		}
	}
	return c, nil
}

func (c Config) Validate() error {
	host, port, err := net.SplitHostPort(c.Server.Listen)
	if err != nil || port == "" || (!loopback(host) && host != "0.0.0.0") {
		return fmt.Errorf("server.listen must specify a loopback host or 0.0.0.0 and a port")
	}
	if c.Server.DataDir == "" || c.Database.File == "." || c.Database.File == ".." || c.Database.File == "" || strings.ContainsAny(c.Database.File, `/\:`) {
		return fmt.Errorf("data_dir is required and database.file must be a plain file name")
	}
	if c.Server.MaxRequestBytes < 1024 || c.Server.MaxRequestBytes > 8<<20 || !in(c.Database.BusyTimeoutMS, 100, 60000) ||
		!in(c.Retrieval.TopK, 1, 50) || !in(c.Retrieval.CandidateLimit, c.Retrieval.TopK, 500) || !in(c.Retrieval.RRFK, 1, 1000) ||
		!in(c.Retrieval.ContextTokenBudget, 128, 16000) || !in(c.Retrieval.QueryTimeoutMS, 50, 120000) || !in(c.Retrieval.VectorScanLimit, 1, 1000000) ||
		!in(c.Jobs.Workers, 1, 8) || !in(c.Jobs.QueueLimit, 1, 100000) || !in(c.Learning.MaxInputTokens, 128, 32000) ||
		!in(c.Maintenance.IntervalHours, 1, 168) || !in(c.Maintenance.MaxMemoriesPerRun, 1, 1000) {
		return fmt.Errorf("server, database, retrieval, jobs, learning or maintenance limits are outside their supported ranges")
	}
	if !c.Learning.RequireEvidence || !c.Skills.RequireReview || c.Skills.AutoInstall {
		return fmt.Errorf("learning evidence and skill review are required, and skills.auto_install must be false")
	}
	if c.Auth.UserID == "" || c.Auth.AdminTokenEnv == "" || len(c.Auth.Profiles) > 64 {
		return fmt.Errorf("invalid authentication configuration")
	}
	for _, e := range []struct {
		name, provider string
		config         Endpoint
	}{
		{"embedding", "openai-compatible", c.Embedding}, {"llm", "openai-compatible", c.LLM}, {"rerank", "http", c.Rerank},
	} {
		if !e.config.Enabled {
			continue
		}
		if e.config.Provider != e.provider || e.config.Model == "" || !in(e.config.TimeoutMS, 50, 120000) || !in(e.config.MaxRunes, 64, 100000) {
			return fmt.Errorf("invalid %s provider, model, timeout or text limit", e.name)
		}
		u, err := url.Parse(e.config.BaseURL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("invalid %s base_url", e.name)
		}
		if !loopback(u.Hostname()) && (!e.config.AllowRemote || u.Scheme != "https") {
			return fmt.Errorf("%s remote URL requires allow_remote and HTTPS", e.name)
		}
	}
	if c.Embedding.Enabled && (!in(c.Embedding.Dimension, 1, 8192) || !in(c.Embedding.BatchSize, 1, 128)) {
		return fmt.Errorf("invalid embedding dimension or batch size")
	}
	return nil
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func in(v, min, max int) bool { return v >= min && v <= max }

func (c Config) DBPath() string { return filepath.Join(c.Server.DataDir, c.Database.File) }

// LocalURL is the HTTP endpoint for clients running on the server machine.
func (c Config) LocalURL() string {
	host, port, err := net.SplitHostPort(c.Server.Listen)
	if err == nil && host == "0.0.0.0" {
		return "http://" + net.JoinHostPort("127.0.0.1", port)
	}
	return "http://" + c.Server.Listen
}

func (c Config) URL() string {
	if c.Client.URL != "" {
		return strings.TrimRight(c.Client.URL, "/")
	}
	return c.LocalURL()
}
