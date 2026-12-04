package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type harnessConfig struct {
	baseURL    string
	mockURL    string
	stateDir   string
	goldenPath string
	client     *http.Client
}

func config() harnessConfig {
	return harnessConfig{baseURL: env("BASE_URL", "http://localhost:8080"), mockURL: env("MOCK_URL", "http://localhost:8090"), stateDir: env("STATE_DIR", "./harness-state"), goldenPath: env("GOLDEN_PATH", "/harness/golden/pack.json"), client: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxIdleConns: 1024, MaxIdleConnsPerHost: 512, MaxConnsPerHost: 512, IdleConnTimeout: 90 * time.Second}}}
}

func (c harnessConfig) call(method, url string, body any, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return response.StatusCode, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return response.StatusCode, fmt.Errorf("%s %s returned %d: %s", method, url, response.StatusCode, string(raw))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return response.StatusCode, fmt.Errorf("decode %s: %w", url, err)
		}
	}
	return response.StatusCode, nil
}

func (c harnessConfig) getJSON(url string, out any) error {
	_, err := c.call(http.MethodGet, url, nil, out)
	return err
}
func (c harnessConfig) postJSON(url string, body, out any) error {
	_, err := c.call(http.MethodPost, url, body, out)
	return err
}
func (c harnessConfig) raw(method, url string, body []byte) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	return response.StatusCode, data, err
}
func (c harnessConfig) publish(raw json.RawMessage) (int64, error) {
	request, err := http.NewRequest(http.MethodPost, c.baseURL+"/rulesets", bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return 0, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return 0, fmt.Errorf("publish returned %d: %s", response.StatusCode, data)
	}
	var result struct {
		Version int64 `json:"version"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return 0, err
	}
	return result.Version, nil
}

func readState(c harnessConfig) (manifest, error) {
	var state manifest
	raw, err := os.ReadFile(filepath.Join(c.stateDir, "manifest.json"))
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(raw, &state)
	return state, err
}
func writeState(c harnessConfig, state manifest) error {
	if err := os.MkdirAll(c.stateDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(c.stateDir, "manifest.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
