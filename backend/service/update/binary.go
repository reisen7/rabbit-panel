package update

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const binaryDownloadTimeout = 30 * time.Minute

type binaryDownload struct {
	url         string
	path        string
	version     string
	expectedSHA string
	startedAt   string
}

func (s *Service) prepareBinaryUpdate(manifest *Manifest) error {
	if err := validateUpdateVersion(manifest.Version); err != nil {
		return err
	}
	if err := s.verifyManifestForUpdate(manifest); err != nil {
		return err
	}
	assetURL, assetName, archKey, err := findBinaryAsset(manifest.Assets)
	if err != nil {
		return err
	}
	expectedSHA, err := requireManifestSHA(manifest, archKey)
	if err != nil {
		return err
	}

	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	binDir := s.updateBinaryDir()
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(binDir, 0700)
	downloadPath := filepath.Join(binDir, assetName)
	if !isPathWithinDir(downloadPath, binDir) {
		return fmt.Errorf("invalid release asset filename: %s", assetName)
	}
	task := binaryDownload{url: assetURL, path: downloadPath, version: manifest.Version, expectedSHA: expectedSHA}
	if err := s.beginDownloadLocked(&task); err != nil {
		return err
	}
	go s.runBinaryDownload(task)
	return nil
}

func (s *Service) beginDownloadLocked(task *binaryDownload) error {
	settings, err := s.loadSettings()
	if err != nil {
		return err
	}
	if previousPath := strings.TrimSpace(settings.PreparedBinaryPath); previousPath != "" && previousPath != task.path && isPathWithinDir(previousPath, s.updateBinaryDir()) {
		_ = os.Remove(previousPath)
	}
	_ = os.Remove(s.updateResultPath())
	settings.clearPreparedBinary()
	settings.LastUpdateStatus = "running"
	settings.LastUpdateError = ""
	task.startedAt = time.Now().Format(time.RFC3339)
	settings.LastUpdateTime = task.startedAt
	if err := s.saveSettings(settings); err != nil {
		return err
	}
	if err := s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:         "running",
		Stage:          "downloading",
		Progress:       0,
		ProgressKnown:  false,
		StartedAt:      task.startedAt,
		LastUpdateTime: settings.LastUpdateTime,
		OwnerPID:       os.Getpid(),
	}); err != nil {
		s.updateStatusLocked("failed", err.Error())
		return err
	}

	s.binaryDownloadActive = true
	return nil
}

// Downloads continue after the initiating HTTP request returns. Only serialize state transitions.
func (s *Service) runBinaryDownload(task binaryDownload) {
	ctx, cancel := context.WithTimeout(context.Background(), binaryDownloadTimeout)
	defer cancel()
	downloadErr := s.downloadBinaryWithProgress(ctx, task)
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	defer func() { s.binaryDownloadActive = false }()
	if downloadErr != nil {
		s.updateStatusLocked("failed", downloadErr.Error())
		s.clearRuntimeUpdateState()
		return
	}
	nextSettings, err := s.loadSettings()
	if err != nil {
		s.updateStatusLocked("failed", err.Error())
		s.clearRuntimeUpdateState()
		return
	}
	nextSettings.PreparedBinaryPath = task.path
	nextSettings.PreparedVersion = task.version
	nextSettings.PreparedSHA256 = task.expectedSHA
	nextSettings.LastUpdateStatus = "downloaded"
	nextSettings.LastUpdateError = ""
	nextSettings.LastUpdateTime = time.Now().Format(time.RFC3339)
	if err := s.saveSettings(nextSettings); err != nil {
		s.updateStatusLocked("failed", err.Error())
		s.clearRuntimeUpdateState()
		return
	}
	if err := s.writeRuntimeUpdateState(runtimeUpdateState{
		Status:             "downloaded",
		Stage:              "downloaded",
		Progress:           100,
		ProgressKnown:      true,
		LastUpdateTime:     nextSettings.LastUpdateTime,
		Prepared:           true,
		PreparedVersion:    nextSettings.PreparedVersion,
		PreparedBinaryPath: nextSettings.PreparedBinaryPath,
		OwnerPID:           os.Getpid(),
	}); err != nil {
		log.Printf("write completed binary download state failed: %v", err)
		s.clearRuntimeUpdateState()
		s.updateStatusLocked("failed", err.Error())
	}
}

type verifiedBinary struct {
	path    string
	version string
	sha256  string
}

// Recheck the on-disk artifact immediately before handing it to the installer.
func (s *Service) verifyPreparedBinary(settings *Settings) (*verifiedBinary, error) {
	preparedPath := strings.TrimSpace(settings.PreparedBinaryPath)
	if preparedPath == "" {
		return nil, errors.New("no prepared update package available")
	}
	if !isPathWithinDir(preparedPath, s.updateBinaryDir()) {
		return nil, errors.New("prepared update package path is outside trusted update directory")
	}
	if err := validateUpdateVersion(settings.PreparedVersion); err != nil {
		return nil, err
	}
	info, err := os.Lstat(preparedPath)
	if err != nil {
		settings.clearPreparedBinary()
		settings.LastUpdateStatus = "failed"
		settings.LastUpdateError = missingPreparedMessage
		settings.LastUpdateTime = time.Now().Format(time.RFC3339)
		_ = s.saveSettings(settings)
		s.clearRuntimeUpdateState()
		return nil, errors.New(missingPreparedMessage)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("prepared update package must be a regular file")
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(settings.PreparedSHA256))
	if !isValidSHA256Hex(expectedSHA) {
		return nil, errors.New("prepared update package missing valid sha256; please download it again")
	}
	actualSHA, err := fileSHA256(preparedPath)
	if err != nil {
		return nil, fmt.Errorf("verify prepared binary failed: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return nil, errors.New("prepared update package sha256 mismatch; refusing to apply")
	}

	return &verifiedBinary{path: preparedPath, version: settings.PreparedVersion, sha256: expectedSHA}, nil
}
