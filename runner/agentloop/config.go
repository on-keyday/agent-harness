//go:build linux

package agentloop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/on-keyday/agent-harness/harnessdirs"
)

const (
	defaultBaseURL = "https://openrouter.ai/api/v1"
	configFileName = "harness-agent.json"
	keyFileName    = "harness-agent-key"
)

// Config is ~/.config/harness/harness-agent.json. Only model has no default.
type Config struct {
	// Model is the provider's name for the model, e.g. "vendor/name".
	Model string `json:"model"`
	// BaseURL is the API's root; /chat/completions is added. https, or http to
	// this machine itself (local).
	BaseURL string `json:"base_url"`
	// KeyFile holds the API key and nothing else; default harness-agent-key
	// beside this file. A relative path is relative to this file.
	KeyFile string `json:"key_file"`
	// MaxTokens is the most one model call may write.
	MaxTokens int `json:"max_tokens"`
	// MaxCallsPerTurn is the most model calls one turn may make.
	MaxCallsPerTurn int `json:"max_calls_per_turn"`
	// MaxSessionCostUSD ends a turn once the calls whose cost the provider
	// reported add up to it.
	MaxSessionCostUSD float64 `json:"max_session_cost_usd"`
	// MaxSessionTokens does the same for the tokens, in and out, of the calls
	// it reported no cost for. Unset, it is defaultSessionTokens, and no limit
	// for a local model: that one costs nothing and never reports a cost.
	MaxSessionTokens *int64 `json:"max_session_tokens"`
}

const defaultSessionTokens = 5_000_000

// local reports a model server on this machine, reached over plain http.
func (c Config) local() bool {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Scheme != "http" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

func defaultConfig() Config {
	return Config{
		BaseURL:           defaultBaseURL,
		MaxTokens:         16384,
		MaxCallsPerTurn:   200,
		MaxSessionCostUSD: 5,
	}
}

// DefaultConfigPath is where the config is read when --config names no other.
func DefaultConfigPath() (string, error) {
	dir, err := harnessdirs.Config()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, configFileName), nil
}

// LoadConfig reads and checks the config at path and the key it names.
func LoadConfig(path string) (Config, string, error) {
	cfg := defaultConfig()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, "", fmt.Errorf(`config: %s is not there; write {"model": "<vendor>/<model>"} in it and the API key in %s beside it (mode 0600), then start a new session: they are read at each start, the runner needs no restart`, path, keyFileName)
	}
	if err != nil {
		return cfg, "", fmt.Errorf("config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // a misspelt limit must not read as the default
	if err := dec.Decode(&cfg); err != nil {
		return cfg, "", fmt.Errorf("config %s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return cfg, "", fmt.Errorf("config %s: text after the object", path)
	}
	if err := cfg.check(); err != nil {
		return cfg, "", fmt.Errorf("config %s: %w", path, err)
	}
	if cfg.MaxSessionTokens == nil {
		n := int64(defaultSessionTokens)
		if cfg.local() {
			n = math.MaxInt64
		}
		cfg.MaxSessionTokens = &n
	}
	keyPath := cfg.KeyFile
	if keyPath == "" {
		keyPath = keyFileName
	}
	if !filepath.IsAbs(keyPath) {
		keyPath = filepath.Join(filepath.Dir(path), keyPath)
	}
	key, err := readKey(keyPath)
	return cfg, key, err
}

func (c Config) check() error {
	if err := checkModel(c.Model); err != nil {
		return err
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return fmt.Errorf("base_url: %w", err)
	}
	if u.Scheme != "https" && !c.local() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("base_url %q must be https://host[/path], or http:// to this machine itself (localhost, 127.0.0.1, [::1])", c.BaseURL)
	}
	if c.MaxTokens <= 0 || c.MaxCallsPerTurn <= 0 || c.MaxSessionCostUSD <= 0 || c.MaxSessionTokens != nil && *c.MaxSessionTokens <= 0 {
		return errors.New("max_tokens, max_calls_per_turn, max_session_cost_usd and max_session_tokens must be above 0")
	}
	return nil
}

// checkModel refuses the two forms of a model name that turn on tools which run
// on the provider's side: the ":online" variant (web search) and a preset,
// whose settings live in the account.
func checkModel(model string) error {
	if strings.TrimSpace(model) == "" {
		return errors.New("model is not set")
	}
	if strings.TrimSpace(model) != model {
		return fmt.Errorf("model %q has spaces around it", model)
	}
	for i, part := range strings.Split(strings.ToLower(model), ":") {
		if i > 0 && part == "online" {
			return fmt.Errorf("model %q: the :online variant searches the web on the provider's side", model)
		}
	}
	if strings.Contains(strings.ToLower(model), "@preset") {
		return fmt.Errorf("model %q: a preset can turn on tools on the provider's side", model)
	}
	return nil
}

// readKey reads the key file, refusing one that anybody but its owner can read.
func readKey(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("key: %s is not there; write the API key in it, on one line (mode 0600), then start a new session", path)
	}
	if err != nil {
		return "", fmt.Errorf("key: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("key: %w", err)
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("key: %s is not a regular file", path)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("key: %s can be read by others (mode %04o); chmod 600 it", path, st.Mode().Perm())
	}
	b, err := io.ReadAll(io.LimitReader(f, 4<<10))
	if err != nil {
		return "", fmt.Errorf("key: %w", err)
	}
	key := strings.TrimSpace(string(b))
	if key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("key: %s must hold the key on one line and nothing else", path)
	}
	return key, nil
}
