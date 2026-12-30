package ssh

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

type fakeRemoteWriter struct {
	dir                string
	extension          bool
	writeErr, closeErr error
	overwriteErr       error
	replacementErr     error
	posixErr           error
	posixCalls         int
}

func (c *fakeRemoteWriter) local(p string) string              { return filepath.Join(c.dir, path.Base(p)) }
func (c *fakeRemoteWriter) Stat(p string) (os.FileInfo, error) { return os.Stat(c.local(p)) }
func (c *fakeRemoteWriter) OpenFile(p string, flags int) (remoteWriteFile, error) {
	f, err := os.OpenFile(c.local(p), flags, 0644)
	if err != nil {
		return nil, err
	}
	return &fakeRemoteFile{File: f, writeErr: c.writeErr, closeErr: c.closeErr}, nil
}
func (c *fakeRemoteWriter) Remove(p string) error { return os.Remove(c.local(p)) }
func (c *fakeRemoteWriter) Rename(old, target string) error {
	if c.overwriteErr != nil {
		if _, err := c.Stat(target); err == nil {
			return c.overwriteErr
		}
	}
	if strings.HasPrefix(path.Base(old), ".rabbit-upload-") && c.replacementErr != nil {
		return c.replacementErr
	}
	return os.Rename(c.local(old), c.local(target))
}
func (c *fakeRemoteWriter) PosixRename(old, target string) error {
	c.posixCalls++
	if c.posixErr != nil {
		return c.posixErr
	}
	return os.Rename(c.local(old), c.local(target))
}
func (c *fakeRemoteWriter) HasExtension(string) (string, bool) { return "1", c.extension }

type fakeRemoteFile struct {
	*os.File
	writeErr, closeErr error
}

func (f *fakeRemoteFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		_, _ = f.File.Write(p[:1])
		return 1, f.writeErr
	}
	return f.File.Write(p)
}
func (f *fakeRemoteFile) WriteString(s string) (int, error) { return f.Write([]byte(s)) }
func (f *fakeRemoteFile) Close() error {
	err := f.File.Close()
	if f.closeErr != nil {
		return f.closeErr
	}
	return err
}
func (f *fakeRemoteFile) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{f}, r)
}

func TestReadBoundedSftpContentEnforcesMaxSize(t *testing.T) {
	exact := strings.Repeat("a", int(sftpMaxReadSize))
	got, err := readBoundedSftpContent(strings.NewReader(exact), sftpMaxReadSize)
	if err != nil {
		t.Fatalf("exact maxBytes rejected: %v", err)
	}
	if got != exact {
		t.Fatal("content mismatch for exact maxBytes")
	}

	if _, err := readBoundedSftpContent(strings.NewReader(exact+"b"), sftpMaxReadSize); err == nil {
		t.Fatal("expected error for maxBytes+1 content")
	}
}

func TestSftpAtomicWritePreservesOriginalOnFailure(t *testing.T) {
	injected := errors.New("remote disk failure")
	unsupported := fmt.Errorf("remote POSIX rename: %w", &sftp.StatusError{Code: uint32(sftp.ErrSSHFxOpUnsupported)})
	overwriteDenied := fmt.Errorf("remote rename: %w", &sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)})
	for _, tc := range []struct {
		name                                   string
		writeErr, closeErr                     error
		extension                              bool
		posixErr, overwriteErr, replacementErr error
		want                                   string
	}{
		{name: "write", writeErr: injected, extension: true, want: "old"},
		{name: "close", closeErr: injected, extension: true, want: "old"},
		{name: "posix replacement", extension: true, want: "new"},
		{name: "standard rename", want: "new"},
		{name: "backup compatibility", overwriteErr: os.ErrExist, want: "new"},
		{name: "wrapped SFTP status errors allow backup compatibility", extension: true, posixErr: unsupported, overwriteErr: overwriteDenied, want: "new"},
		{name: "generic POSIX error does not use backup", extension: true, posixErr: injected, want: "old"},
		{name: "compatible replacement fails restores old", overwriteErr: overwriteDenied, replacementErr: injected, want: "old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cl := &fakeRemoteWriter{dir: t.TempDir(), extension: tc.extension, writeErr: tc.writeErr, closeErr: tc.closeErr,
				overwriteErr: tc.overwriteErr, replacementErr: tc.replacementErr, posixErr: tc.posixErr}
			target := "/remote/config"
			if err := os.WriteFile(cl.local(target), []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			before, _ := cl.Stat(target)
			err := writeSftpAtomic(cl, target, strings.NewReader("new"))
			if tc.want == "old" && !errors.Is(err, injected) || tc.want == "new" && err != nil {
				t.Fatalf("write err=%v", err)
			}
			data, _ := os.ReadFile(cl.local(target))
			after, _ := cl.Stat(target)
			if string(data) != tc.want || before.Mode().Perm() != after.Mode().Perm() {
				t.Fatalf("data=%s mode=%v want %s %v", data, after.Mode(), tc.want, before.Mode())
			}
			entries, _ := os.ReadDir(cl.dir)
			if len(entries) != 1 {
				t.Fatalf("temporary files remained: %v", entries)
			}
			if tc.extension && tc.want == "new" && cl.posixCalls != 1 {
				t.Fatal("POSIX rename not used")
			}
		})
	}
}

func TestSftpUploadRequiresConfirmationAndRejectsDirectories(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.InMemHandler())
	go func() {
		defer server.Close()
		_ = server.Serve()
	}()
	defer clientConn.Close()
	cl, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	svc := &Service{}
	if err := svc.SftpUpload(cl, "/", "target", []byte("old"), false); err != nil {
		t.Fatal(err)
	}
	if err := svc.SftpUpload(cl, "/", "target", []byte("new"), false); !errors.Is(err, ErrFileExists) {
		t.Fatalf("unexpected conflict: %v", err)
	}
	if got, err := svc.SftpRead(cl, "/target"); err != nil || got != "old" {
		t.Fatalf("original changed: %q, %v", got, err)
	}
	if err := svc.SftpUpload(cl, "/", "target", []byte("new"), true); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.SftpRead(cl, "/target"); err != nil || got != "new" {
		t.Fatalf("replacement failed: %q, %v", got, err)
	}
	if err := cl.Mkdir("/folder"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SftpUpload(cl, "/", "folder", nil, true); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("directory accepted: %v", err)
	}
	if err := cl.Symlink("/missing", "/link"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SftpUpload(cl, "/", "link", nil, false); !errors.Is(err, ErrFileExists) {
		t.Fatalf("dangling symlink accepted: %v", err)
	}
	if entries, err := cl.ReadDir("/"); err != nil || len(entries) != 3 {
		t.Fatalf("unexpected remote files: %v, %v", entries, err)
	}
}
