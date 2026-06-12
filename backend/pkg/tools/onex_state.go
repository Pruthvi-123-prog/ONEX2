package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type onexStateStore struct {
	flowID  int64
	dataDir string
}

func newONEXStateStore(flowID int64, dataDir string) *onexStateStore {
	return &onexStateStore{
		flowID:  flowID,
		dataDir: dataDir,
	}
}

func (s *onexStateStore) baseDir() string {
	return filepath.Join(s.dataDir, fmt.Sprintf("flow-%d-data", s.flowID), "onex")
}

func (s *onexStateStore) ensureDir() error {
	return os.MkdirAll(s.baseDir(), 0755)
}

func (s *onexStateStore) path(name string) string {
	return filepath.Join(s.baseDir(), name)
}

func (s *onexStateStore) load(name string, dst any) error {
	if err := s.ensureDir(); err != nil {
		return err
	}

	data, err := os.ReadFile(s.path(name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(data) == 0 {
		return nil
	}

	return json.Unmarshal(data, dst)
}

func (s *onexStateStore) save(name string, src any) error {
	if err := s.ensureDir(); err != nil {
		return err
	}

	data, err := json.MarshalIndent(src, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(s.path(name), data, 0644)
}
