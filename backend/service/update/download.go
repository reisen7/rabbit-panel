package update

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const downloadBufferBytes = 64 * 1024

type downloadLog func(string, ...any)

func (s *Service) downloadBinaryWithProgress(ctx context.Context, task binaryDownload) error {
	if err := s.ensureUpdateDir(); err != nil {
		return err
	}
	logFile, err := os.OpenFile(s.updateLogPath(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer logFile.Close()

	writeLog := func(format string, args ...any) {
		fmt.Fprintf(logFile, format+"\n", args...)
	}
	cleanupOutput := true
	defer func() {
		if cleanupOutput {
			_ = os.Remove(task.path)
		}
	}()

	writeLog("[%s] binary update started", time.Now().Format(time.RFC3339))

	urls := []string{task.url}
	if proxied := applyDownloadProxy(task.url, os.Getenv("RABBIT_UPDATE_DOWNLOAD_PROXY")); proxied != task.url {
		urls = []string{proxied, task.url}
	}

	var lastErr error
	for _, url := range urls {
		writeLog("download url: %s", url)
		attempt := task
		attempt.url = url
		if err := s.downloadBinaryAttempt(ctx, attempt, writeLog); err != nil {
			writeLog("download via %s failed: %v", url, err)
			lastErr = err
			_ = os.Remove(task.path)
			continue
		}
		cleanupOutput = false
		return nil
	}
	return lastErr
}

func (s *Service) downloadBinaryAttempt(ctx context.Context, task binaryDownload, writeLog downloadLog) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, task.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "rabbit-panel")

	resp, err := s.downloadClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("download failed: %s %s", resp.Status, strings.TrimSpace(string(body)))
	}

	writeLog("content length: %d", resp.ContentLength)
	reportProgress := func(stage string, percent int, known bool) {
		s.reportDownloadProgress(writeLog, task.startedAt, stage, percent, known)
	}
	reportProgress("downloading", 0, resp.ContentLength > 0)
	out, err := os.OpenFile(task.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	defer out.Close()
	actualSHA, err := copyAndHashBinary(out, resp, reportProgress)
	if err != nil {
		return err
	}
	reportProgress("verifying", 100, true)
	if err := out.Chmod(0755); err != nil {
		return err
	}
	writeLog("download completed")
	writeLog("binary chmod +x completed")

	expectedSHA := task.expectedSHA
	if !isValidSHA256Hex(expectedSHA) {
		return errors.New("missing valid expected sha256")
	}
	writeLog("verifying sha256")
	if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(strings.ToLower(strings.TrimSpace(expectedSHA)))) != 1 {
		return fmt.Errorf("sha256 mismatch: expected %s got %s", expectedSHA, actualSHA)
	}
	writeLog("sha256 verified")

	return nil
}

func copyAndHashBinary(out io.Writer, resp *http.Response, reportProgress func(string, int, bool)) (string, error) {
	hasher := sha256.New()
	reader := io.TeeReader(resp.Body, hasher)
	buffer := make([]byte, downloadBufferBytes)
	var downloaded int64
	lastPercent := -1
	for {
		n, readErr := reader.Read(buffer)
		if n > 0 {
			if _, err := out.Write(buffer[:n]); err != nil {
				return "", err
			}
			downloaded += int64(n)
		}
		if n > 0 && resp.ContentLength > 0 {
			percent := min(100, int(downloaded*100/resp.ContentLength))
			if percent != lastPercent {
				reportProgress("downloading", percent, true)
				lastPercent = percent
			}
		}
		if readErr == io.EOF {
			return hex.EncodeToString(hasher.Sum(nil)), nil
		}
		if readErr != nil {
			return "", readErr
		}
	}
}

func (s *Service) reportDownloadProgress(writeLog downloadLog, startedAt, stage string, percent int, known bool) {
	writeLog("PROGRESS:%d", percent)
	if err := s.writeRuntimeUpdateState(runtimeUpdateState{
		Status: "running", Stage: stage, Progress: percent, ProgressKnown: known,
		StartedAt: startedAt, LastUpdateTime: time.Now().Format(time.RFC3339), OwnerPID: os.Getpid(),
	}); err != nil {
		writeLog("write download progress state failed (%s, %d%%): %v", stage, percent, err)
	}
}

func applyDownloadProxy(rawURL, proxy string) string {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		return rawURL
	}
	lowerProxy := strings.ToLower(proxy)
	if !strings.HasPrefix(lowerProxy, "https://") && !strings.HasPrefix(lowerProxy, "http://") {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return rawURL
	}
	return strings.TrimRight(proxy, "/") + "/" + rawURL
}
