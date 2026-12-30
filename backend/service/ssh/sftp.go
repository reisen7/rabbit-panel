package ssh

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SftpEntry 远端文件条目
type SftpEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	IsLink  bool   `json:"is_link"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime string `json:"mod_time"`
}

// NewSftpClient 建立 SSH 连接并在其上开启 SFTP 子系统。
// 返回的 sftp.Client 与底层 ssh.Client 都需要关闭（先关 sftp 再关 ssh）。
func (s *Service) NewSftpClient(host string, port int, username, password string) (*sftp.Client, *ssh.Client, error) {
	conn, err := s.NewClient(host, port, username, password)
	if err != nil {
		return nil, nil, err
	}
	cl, err := sftp.NewClient(conn)
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("SFTP 子系统不可用: %w", err)
	}
	return cl, conn, nil
}

// SftpList 列出远端目录内容（符号链接解析一次，判断其指向是否为目录）
func (s *Service) SftpList(cl *sftp.Client, dir string) ([]*SftpEntry, error) {
	if dir == "" {
		dir = "/"
	}
	infos, err := cl.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]*SftpEntry, 0, len(infos))
	for _, fi := range infos {
		p := path.Join(dir, fi.Name())
		isDir := fi.IsDir()
		isLink := fi.Mode()&os.ModeSymlink != 0
		if isLink && !isDir {
			if st, err := cl.Stat(p); err == nil {
				isDir = st.IsDir()
			}
		}
		entries = append(entries, &SftpEntry{
			Name:    fi.Name(),
			Path:    p,
			IsDir:   isDir,
			IsLink:  isLink,
			Size:    fi.Size(),
			Mode:    fi.Mode().String(),
			ModTime: fi.ModTime().Format("2006-01-02 15:04:05"),
		})
	}
	return entries, nil
}

const sftpMaxReadSize = 2 * 1024 * 1024

// SftpRead 读取远端文本文件（限 2MB，超出提示下载查看）
func (s *Service) SftpRead(cl *sftp.Client, p string) (string, error) {
	st, err := cl.Stat(p)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", fmt.Errorf("该路径是目录")
	}
	if st.Size() > sftpMaxReadSize {
		return "", fmt.Errorf("文件过大（>2MB），请下载后查看")
	}
	f, err := cl.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return readBoundedSftpContent(f, sftpMaxReadSize)
}

// readBoundedSftpContent 在读取阶段再次限制大小，防止 Stat 之后文件增长绕过上限。
func readBoundedSftpContent(r io.Reader, maxBytes int64) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > maxBytes {
		return "", fmt.Errorf("文件过大（>2MB），请下载后查看")
	}
	return string(data), nil
}

// SftpWrite 覆盖写入远端文本文件
func (s *Service) SftpWrite(cl *sftp.Client, p, content string) error {
	return writeSftpTarget(cl, p, strings.NewReader(content))
}

// SftpMkdir 递归创建远端目录
func (s *Service) SftpMkdir(cl *sftp.Client, p string) error {
	return cl.MkdirAll(p)
}

// SftpDelete 删除远端文件/目录；目录递归删除（符号链接只删链接本身，不跟随）
func (s *Service) SftpDelete(cl *sftp.Client, p string) error {
	if p == "" || strings.TrimSpace(p) == "" || strings.ContainsRune(p, '\x00') || !path.IsAbs(p) {
		return fmt.Errorf("拒绝删除无效或根目录路径: %q", p)
	}
	cleanPath := path.Clean(p)
	if cleanPath == "/" || cleanPath == "." || cleanPath == ".." {
		return fmt.Errorf("拒绝删除无效或根目录路径: %q", p)
	}
	p = cleanPath
	st, err := cl.Lstat(p)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return cl.Remove(p)
	}
	children, err := cl.ReadDir(p)
	if err != nil {
		return err
	}
	for _, child := range children {
		name := child.Name()
		if name == "." || name == ".." || strings.ContainsRune(name, '/') {
			continue
		}
		if err := s.SftpDelete(cl, path.Join(p, name)); err != nil {
			return err
		}
	}
	return cl.RemoveDirectory(p)
}

// SftpRename 重命名/移动远端文件（优先 PosixRename 覆盖语义，不支持时回退 Rename）
func (s *Service) SftpRename(cl *sftp.Client, oldPath, newPath string) error {
	if err := cl.PosixRename(oldPath, newPath); err != nil {
		return cl.Rename(oldPath, newPath)
	}
	return nil
}

// SftpOpen 打开远端文件供下载，返回文件句柄与大小（调用方负责关闭）
func (s *Service) SftpOpen(cl *sftp.Client, p string) (*sftp.File, int64, error) {
	st, err := cl.Stat(p)
	if err != nil {
		return nil, 0, err
	}
	if st.IsDir() {
		return nil, 0, fmt.Errorf("目录不能直接下载")
	}
	f, err := cl.Open(p)
	if err != nil {
		return nil, 0, err
	}
	return f, st.Size(), nil
}

var (
	ErrFileExists     = errors.New("目标文件已存在")
	ErrNotRegularFile = errors.New("目标不是普通文件")
)

// SftpUpload only follows the existing replacement path after confirmation.
func (s *Service) SftpUpload(cl *sftp.Client, dir, name string, data []byte, overwrite bool) error {
	target := path.Join(dir, name)
	if overwrite {
		return writeSftpTarget(cl, target, bytes.NewReader(data))
	}
	if _, err := cl.Lstat(target); err == nil {
		return ErrFileExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	tmp, err := stageSftpFile(sftpWriterClient{cl}, target, bytes.NewReader(data), nil)
	if err != nil {
		return err
	}
	defer cl.Remove(tmp)
	// SFTP v3 Rename, unlike PosixRename, must not replace a target that
	// appeared while uploading. Never fall back to the backup/replace path.
	if err := cl.Rename(tmp, target); err != nil {
		if _, statErr := cl.Lstat(target); statErr == nil {
			return ErrFileExists
		}
		return err
	}
	return nil
}

func writeSftpTarget(cl *sftp.Client, target string, src io.Reader) error {
	// Direct OpenFile used to follow links. Resolve the final link first so an
	// atomic rename won't silently replace the link itself with a regular file.
	for i := 0; i < 40; i++ {
		info, err := cl.Lstat(target)
		if os.IsNotExist(err) || (err == nil && info.Mode()&os.ModeSymlink == 0) {
			return writeSftpAtomic(sftpWriterClient{cl}, target, src)
		}
		if err != nil {
			return err
		}
		next, err := cl.ReadLink(target)
		if err != nil {
			return err
		}
		if !path.IsAbs(next) {
			next = path.Join(path.Dir(target), next)
		}
		target = next
	}
	return fmt.Errorf("远端符号链接层数过多: %s", target)
}

type remoteWriteFile interface {
	io.WriteCloser
	Chmod(os.FileMode) error
}

type remoteFileWriter interface {
	Stat(string) (os.FileInfo, error)
	OpenFile(string, int) (remoteWriteFile, error)
	Remove(string) error
	Rename(string, string) error
	PosixRename(string, string) error
	HasExtension(string) (string, bool)
}

type sftpWriterClient struct{ *sftp.Client }

func (c sftpWriterClient) OpenFile(name string, flags int) (remoteWriteFile, error) {
	return c.Client.OpenFile(name, flags)
}

func writeSftpAtomic(cl remoteFileWriter, target string, src io.Reader) error {
	info, err := cl.Stat(target)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if info != nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrNotRegularFile, target)
	}
	tmp, err := stageSftpFile(cl, target, src, info)
	if err != nil {
		return err
	}
	defer cl.Remove(tmp)
	if _, ok := cl.HasExtension("posix-rename@openssh.com"); ok {
		err := cl.PosixRename(tmp, target)
		if !isSftpFxError(err, uint32(sftp.ErrSSHFxOpUnsupported)) {
			return err
		}
	}
	// Some SFTP v3 servers do not allow overwriting an existing path with
	// Rename. Keep the old data in a unique sibling backup until installation
	// succeeds; if restoration fails, report where the old file remains.
	return replaceSftpCompatible(cl, tmp, target, info != nil)
}

func stageSftpFile(cl remoteFileWriter, target string, src io.Reader, info os.FileInfo) (string, error) {
	tmp := path.Join(path.Dir(target), ".rabbit-upload-"+uuid.NewString())
	f, err := cl.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return "", err
	}
	var writeErr error
	if info != nil {
		writeErr = f.Chmod(info.Mode().Perm())
	}
	if writeErr == nil {
		_, writeErr = io.Copy(f, src)
	}
	closeErr := f.Close()
	if writeErr != nil {
		_ = cl.Remove(tmp)
		return "", writeErr
	}
	if closeErr != nil {
		_ = cl.Remove(tmp)
		return "", closeErr
	}
	return tmp, nil
}

func isSftpFxError(err error, code uint32) bool {
	var status *sftp.StatusError
	return errors.As(err, &status) && uint32(status.FxCode()) == code
}

func replaceSftpCompatible(cl remoteFileWriter, tmp, target string, existed bool) error {
	err := cl.Rename(tmp, target)
	if err == nil || !existed {
		return err
	}
	// Only a definite server rejection may trigger the backup path; a lost
	// connection leaves the outcome of the first rename ambiguous.
	if !os.IsExist(err) && !isSftpFxError(err, uint32(sftp.ErrSSHFxFailure)) {
		return err
	}
	if _, statErr := cl.Stat(tmp); statErr != nil {
		return err
	}
	// A failed rename may mean the original path became a directory.
	if current, statErr := cl.Stat(target); statErr != nil {
		return errors.Join(err, statErr)
	} else if !current.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrNotRegularFile, target)
	}
	backup := path.Join(path.Dir(target), ".rabbit-backup-"+uuid.NewString())
	if backupErr := cl.Rename(target, backup); backupErr != nil {
		return errors.Join(err, fmt.Errorf("备份原文件: %w", backupErr))
	}
	if replaceErr := cl.Rename(tmp, target); replaceErr != nil {
		if restoreErr := cl.Rename(backup, target); restoreErr != nil {
			return errors.Join(replaceErr, fmt.Errorf("恢复原文件失败，原文件备份在 %s: %w", backup, restoreErr))
		}
		return replaceErr
	}
	if err := cl.Remove(backup); err != nil {
		return fmt.Errorf("替换成功，但清理原文件备份 %s 失败: %w", backup, err)
	}
	return nil
}
