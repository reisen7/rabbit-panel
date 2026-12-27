package compose

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

var ErrFileChanged = errors.New("Compose 文件已被修改或删除，请保留草稿并重新加载")

func FileETag(content string) string {
	return fmt.Sprintf("\"%x\"", sha256.Sum256([]byte(content)))
}

// EnvFileETag distinguishes a missing .env file from an existing empty .env file
// so concurrent creation of an empty .env is detected by optimistic locking.
func EnvFileETag(content string, exists bool) string {
	if !exists {
		return `"missing"`
	}
	return FileETag(content)
}

// Proxies and CDNs commonly weaken ETags to W/"..." after gzip; compare the opaque value only.
func normalizeETag(etag string) string {
	etag = strings.TrimSpace(etag)
	if strings.HasPrefix(etag, "W/") || strings.HasPrefix(etag, "w/") {
		etag = strings.TrimSpace(etag[2:])
	}
	return etag
}

// 读取版本和写入共享同一临界区，避免两个页面都通过检查后互相覆盖。
// 旧客户端没有 If-Match，保留原有直接保存行为。
func (s *Service) SaveProjectFile(name, content, expectedETag string) error {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	if expectedETag != "" {
		current, err := s.fileRepo.GetComposeFile(name)
		if errors.Is(err, fs.ErrNotExist) {
			return ErrFileChanged
		}
		if err != nil {
			return fmt.Errorf("读取 Compose 文件版本: %w", err)
		}
		// A non-empty but malformed validator must never bypass the revision check.
		if normalized := normalizeETag(expectedETag); normalized == "" || FileETag(current) != normalized {
			return ErrFileChanged
		}
	}
	return s.fileRepo.SaveComposeFile(name, content)
}

// SaveProjectEnvFile 与 Compose 文件共享 filesMu 临界区；.env 尚不存在时
// 以 EnvFileETag("", false) 作为初始版本，旧客户端（无 expectedETag）直接保存。
func (s *Service) SaveProjectEnvFile(name, content, expectedETag string) error {
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	if expectedETag != "" {
		current, exists, err := s.fileRepo.GetComposeEnvFile(name)
		if err != nil {
			return fmt.Errorf("读取 Compose .env 文件版本: %w", err)
		}
		// A non-empty but malformed validator must never bypass the revision check.
		if normalized := normalizeETag(expectedETag); normalized == "" || EnvFileETag(current, exists) != normalized {
			return ErrFileChanged
		}
	}
	return s.fileRepo.SaveComposeEnvFile(name, content)
}
