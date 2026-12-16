package ssh

import (
	"fmt"
	"io"
	"os"
	"path"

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
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// SftpWrite 覆盖写入远端文本文件
func (s *Service) SftpWrite(cl *sftp.Client, p, content string) error {
	f, err := cl.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write([]byte(content))
	return err
}

// SftpMkdir 递归创建远端目录
func (s *Service) SftpMkdir(cl *sftp.Client, p string) error {
	return cl.MkdirAll(p)
}

// SftpDelete 删除远端文件/目录；目录递归删除（符号链接只删链接本身，不跟随）
func (s *Service) SftpDelete(cl *sftp.Client, p string) error {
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
		if err := s.SftpDelete(cl, path.Join(p, child.Name())); err != nil {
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

// SftpUpload 把数据写入远端目录下的文件（覆盖已存在文件）
func (s *Service) SftpUpload(cl *sftp.Client, dir, name string, data []byte) error {
	f, err := cl.OpenFile(path.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}
