package config

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const AdminTokenPrefix = "avm_a_"
const ProjectTokenPrefix = "avm_p_"

func NewToken(prefix string) (string, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(bytes[:]), nil
}

func DefaultFile() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "aivemem", "config.toml"), nil
}

func Initialize(path, dataDir string) (string, string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		if err != nil {
			return "", "", err
		}
		return "", "", fmt.Errorf("configuration already exists: %s", path)
	}
	dir := filepath.Dir(path)
	if dataDir == "" {
		dataDir = filepath.Join(dir, "data")
	}
	dataDir, err = filepath.Abs(dataDir)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	name := filepath.Base(path) + ".admin-token"
	body, err := toml.Marshal(map[string]any{
		"server": map[string]string{"data_dir": dataDir},
		"auth":   map[string]string{"admin_token_file": name},
	})
	if err != nil {
		return "", "", err
	}
	token, err := NewToken(AdminTokenPrefix)
	if err != nil {
		return "", "", err
	}
	secret := filepath.Join(dir, name)
	if err := WritePrivateFile(secret, []byte(token+"\n")); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", "", err
		}
		saved, err := ReadTokenFile(secret)
		if err != nil || !strings.HasPrefix(saved, AdminTokenPrefix) {
			return "", "", fmt.Errorf("existing administrator credential file cannot be reused: %s", secret)
		}
	}
	if err := WritePrivateFile(path, body); err != nil {
		return "", "", err
	}
	return path, dataDir, nil
}

func (c Config) AdminToken() (string, error) {
	if token := os.Getenv(c.Auth.AdminTokenEnv); token != "" {
		return token, nil
	}
	if c.Auth.AdminTokenFile != "" {
		return ReadTokenFile(c.Auth.AdminTokenFile)
	}
	return "", nil
}

func ValidToken(token string) bool {
	return len(token) >= 24 && len(token) <= 512 && !strings.ContainsAny(token, " \t\r\n")
}

func ReadTokenFile(path string) (string, error) {
	token, err := readPrivateCredential(path, 1024)
	if err != nil {
		return "", err
	}
	if !ValidToken(token) {
		return "", fmt.Errorf("invalid credential in token file")
	}
	return token, nil
}

// APIKey reads the endpoint's environment variable or its private credential file.
func (e Endpoint) APIKey() (string, error) {
	if key := os.Getenv(e.APIKeyEnv); key != "" {
		return key, nil
	}
	if e.APIKeyFile == "" {
		return "", nil
	}
	key, err := readPrivateCredential(e.APIKeyFile, 8192)
	if err != nil {
		return "", err
	}
	if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r < '!' || r > '~' }) {
		return "", fmt.Errorf("invalid API key in credential file")
	}
	return key, nil
}

func readPrivateCredential(path string, limit int64) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || !privateFileMode(info.Mode()) {
		return "", fmt.Errorf("credential file must be a regular private file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", fmt.Errorf("credential file changed while opening it")
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(body)) > limit {
		return "", fmt.Errorf("credential file is too large")
	}
	return strings.TrimRight(string(body), "\r\n"), nil
}

func WritePrivateFile(path string, body []byte) error {
	file, err := createPrivateFile(path)
	if err != nil {
		return err
	}
	if _, err = file.Write(body); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
