package compose

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
)

var ErrFileChanged = errors.New("Compose 文件已被修改或删除，请保留草稿并重新加载")

func FileETag(content string) string {
	return fmt.Sprintf("\"%x\"", sha256.Sum256([]byte(content)))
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
		if FileETag(current) != expectedETag {
			return ErrFileChanged
		}
	}
	return s.fileRepo.SaveComposeFile(name, content)
}
