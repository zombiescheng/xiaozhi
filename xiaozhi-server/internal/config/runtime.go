package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// LoadRuntime keeps admin changes outside the tracked template. Each deployment
// profile has its own overrides. Unchanged fields still follow the base file.
func LoadRuntime(template, dir string) (*Config, string, error) {
	cfg, err := Load(template)
	if err != nil {
		return nil, "", err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, filepath.Base(template))
	if a, e := os.Stat(template); e == nil {
		if b, e := os.Stat(path); e == nil && os.SameFile(a, b) {
			return nil, "", fmt.Errorf("运行配置不能覆盖模板 %s", template)
		}
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// No engine override until the first save.
		data = []byte("capabilities:\n    tts: {}\n")
		if err = writePrivate(path, data); err != nil {
			return nil, "", err
		}
	} else if err != nil {
		return nil, "", err
	}
	if err = yaml.Unmarshal(data, cfg); err != nil {
		return nil, "", fmt.Errorf("解析管理台设置 %s: %w", path, err)
	}
	cfg.Capabilities.LLM.normalize()
	return cfg, path, nil
}

// Write in the same directory before replacing the old file, including secrets.
func writePrivate(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
