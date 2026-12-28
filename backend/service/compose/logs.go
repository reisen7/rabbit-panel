package compose

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	filerepo "rabbit-panel/repository/file"
)

var (
	// ErrProjectNotFound is returned when a compose project directory or file is missing.
	ErrProjectNotFound = errors.New("Compose project not found")
	// ErrInvalidLogOption is returned when a log streaming option is missing or unsafe.
	ErrInvalidLogOption = errors.New("invalid log option")
)

var logServiceNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

const (
	defaultLogTail = "200"
	maxLogTail     = 10000
)

// ProjectLogOptions controls how compose project logs are streamed.
type ProjectLogOptions struct {
	Tail       string
	Follow     bool
	Timestamps bool
	Service    string
}

// ValidateProjectLogOptions normalizes and validates log options before any response is written.
func ValidateProjectLogOptions(opts ProjectLogOptions) (ProjectLogOptions, error) {
	tail := opts.Tail
	if tail == "" {
		tail = defaultLogTail
	}
	if tail != "all" {
		if tail == "" || tail[0] == '+' || tail[0] == '-' {
			return ProjectLogOptions{}, fmt.Errorf("%w: tail must be all or a positive integer", ErrInvalidLogOption)
		}
		for i := 0; i < len(tail); i++ {
			if tail[i] < '0' || tail[i] > '9' {
				return ProjectLogOptions{}, fmt.Errorf("%w: tail must be all or a positive integer", ErrInvalidLogOption)
			}
		}
		n, err := strconv.Atoi(tail)
		if err != nil || n < 1 || n > maxLogTail {
			return ProjectLogOptions{}, fmt.Errorf("%w: tail must be between 1 and %d", ErrInvalidLogOption, maxLogTail)
		}
	}
	if opts.Service != "" && !logServiceNamePattern.MatchString(opts.Service) {
		return ProjectLogOptions{}, fmt.Errorf("%w: invalid service name", ErrInvalidLogOption)
	}
	opts.Tail = tail
	return opts, nil
}

// StreamProjectLogs runs `docker compose logs` for a project and copies its output to writer.
func (s *Service) StreamProjectLogs(ctx context.Context, name string, opts ProjectLogOptions, writer io.Writer) error {
	if err := filerepo.ValidateComposeProjectName(name); err != nil {
		return err
	}
	validated, err := ValidateProjectLogOptions(opts)
	if err != nil {
		return err
	}

	s.filesMu.RLock()
	dir := s.fileRepo.GetComposeProjectDir(name)
	filePath, resolveErr := resolveExistingComposeFile(dir)
	s.filesMu.RUnlock()
	if resolveErr != nil {
		return resolveErr
	}

	args := []string{"compose", "-f", filepath.Base(filePath), "logs", "--tail", validated.Tail}
	if validated.Follow {
		args = append(args, "-f")
	}
	if validated.Timestamps {
		args = append(args, "-t")
	}
	if validated.Service != "" {
		args = append(args, validated.Service)
	}
	// The command can outlive the lock; resolve everything under the lock, then release it.
	return s.commandRunner()(ctx, dir, args, writer)
}

func resolveExistingComposeFile(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrProjectNotFound
		}
		return "", err
	}
	if !info.IsDir() {
		return "", ErrProjectNotFound
	}
	filePath, err := filerepo.ResolveComposeFile(dir)
	if err != nil {
		return "", err
	}
	info, err = os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrProjectNotFound
		}
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", ErrProjectNotFound
	}
	return filePath, nil
}
