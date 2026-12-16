package file

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// UpdateSettingsRecord stores persisted update state.
type UpdateSettingsRecord struct {
	IgnoredVersion     string `json:"ignored_version"`
	LastCheckTime      string `json:"last_check_time"`
	LastUpdateTime     string `json:"last_update_time"`
	LastUpdateStatus   string `json:"last_update_status"`
	LastUpdateError    string `json:"last_update_error"`
	PreparedBinaryPath string `json:"prepared_binary_path"`
	PreparedVersion    string `json:"prepared_version"`
	PreparedSHA256     string `json:"prepared_sha256,omitempty"`
}

// LoadUpdateSettings loads persisted update settings (always returns a copy).
func (r *Store) LoadUpdateSettings() (*UpdateSettingsRecord, error) {
	r.updateLock.RLock()
	if r.updateSettings != nil {
		copied := *r.updateSettings
		r.updateLock.RUnlock()
		return &copied, nil
	}
	r.updateLock.RUnlock()

	r.updateLock.Lock()
	defer r.updateLock.Unlock()
	if r.updateSettings != nil {
		copied := *r.updateSettings
		return &copied, nil
	}

	dir := filepath.Dir(r.updateFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}

	data, err := os.ReadFile(r.updateFile)
	if err != nil {
		if os.IsNotExist(err) {
			r.updateSettings = &UpdateSettingsRecord{}
			return &UpdateSettingsRecord{}, nil
		}
		return nil, err
	}

	var settings UpdateSettingsRecord
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, err
	}

	stored := settings
	r.updateSettings = &stored
	copied := settings
	return &copied, nil
}

// SaveUpdateSettings persists update settings (serialized under lock).
func (r *Store) SaveUpdateSettings(settings *UpdateSettingsRecord) error {
	var copied UpdateSettingsRecord
	if settings != nil {
		copied = *settings
	}

	r.updateLock.Lock()
	defer r.updateLock.Unlock()

	dir := filepath.Dir(r.updateFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	data, err := json.MarshalIndent(&copied, "", "  ")
	if err != nil {
		return err
	}

	if err := writePrivateFileAtomic(r.updateFile, data, 0600); err != nil {
		return err
	}

	stored := copied
	r.updateSettings = &stored
	return nil
}
