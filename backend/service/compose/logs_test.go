package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestStreamProjectLogsBuildsCommandArgs(t *testing.T) {
	cases := []struct {
		name string
		opts ProjectLogOptions
		want []string
	}{
		{
			name: "default tail without follow timestamps or service",
			opts: ProjectLogOptions{},
			want: []string{"compose", "-f", "docker-compose.yml", "logs", "--tail", "200"},
		},
		{
			name: "explicit follow timestamps service and tail",
			opts: ProjectLogOptions{Tail: "50", Follow: true, Timestamps: true, Service: "web-1"},
			want: []string{"compose", "-f", "docker-compose.yml", "logs", "--tail", "50", "-f", "-t", "web-1"},
		},
		{
			name: "all tail",
			opts: ProjectLogOptions{Tail: "all", Service: "api.v2"},
			want: []string{"compose", "-f", "docker-compose.yml", "logs", "--tail", "all", "api.v2"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotDir string
			var gotArgs []string
			runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
				gotDir = dir
				gotArgs = append([]string(nil), args...)
				fmt.Fprintln(output, "hello")
				return nil
			}
			svc, repo := newActionTestService(t, runner, "demo")

			var out bytes.Buffer
			if err := svc.StreamProjectLogs(context.Background(), "demo", tc.opts, &out); err != nil {
				t.Fatalf("StreamProjectLogs: %v", err)
			}
			if gotDir != repo.GetComposeProjectDir("demo") {
				t.Fatalf("dir = %q, want %q", gotDir, repo.GetComposeProjectDir("demo"))
			}
			if strings.Join(gotArgs, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("args = %v, want %v", gotArgs, tc.want)
			}
			if out.String() != "hello\n" {
				t.Fatalf("output = %q", out.String())
			}
		})
	}
}

func TestValidateProjectLogOptionsRejectsInvalidValues(t *testing.T) {
	validTails := []string{"", "all", "1", "200", "10000"}
	for _, tail := range validTails {
		if _, err := ValidateProjectLogOptions(ProjectLogOptions{Tail: tail}); err != nil {
			t.Errorf("tail %q rejected: %v", tail, err)
		}
	}
	invalidTails := []string{"0", "-1", "-f", "10001", "abc", "+5", " 10", "1.5", "999999999999999999999"}
	for _, tail := range invalidTails {
		if _, err := ValidateProjectLogOptions(ProjectLogOptions{Tail: tail}); !errors.Is(err, ErrInvalidLogOption) {
			t.Errorf("tail %q err = %v, want ErrInvalidLogOption", tail, err)
		}
	}

	validServices := []string{"", "web", "a.b_c-1", strings.Repeat("a", 128)}
	for _, service := range validServices {
		if _, err := ValidateProjectLogOptions(ProjectLogOptions{Service: service}); err != nil {
			t.Errorf("service %q rejected: %v", service, err)
		}
	}
	invalidServices := []string{"-flag", "--tail", "bad name", ".hidden", "web/x", "web;rm", strings.Repeat("a", 129)}
	for _, service := range invalidServices {
		if _, err := ValidateProjectLogOptions(ProjectLogOptions{Service: service}); !errors.Is(err, ErrInvalidLogOption) {
			t.Errorf("service %q err = %v, want ErrInvalidLogOption", service, err)
		}
	}
}

func TestStreamProjectLogsRejectsInvalidOptionsBeforeRunningCommand(t *testing.T) {
	runnerCalled := false
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		runnerCalled = true
		return nil
	}
	svc, _ := newActionTestService(t, runner, "demo")

	for _, opts := range []ProjectLogOptions{
		{Tail: "-1"},
		{Service: "-f"},
		{Service: "--follow"},
	} {
		err := svc.StreamProjectLogs(context.Background(), "demo", opts, io.Discard)
		if !errors.Is(err, ErrInvalidLogOption) {
			t.Fatalf("opts %+v err = %v, want ErrInvalidLogOption", opts, err)
		}
	}
	if runnerCalled {
		t.Fatal("command runner invoked for invalid options")
	}
}

func TestStreamProjectLogsMissingProjectReturnsNotFound(t *testing.T) {
	runnerCalled := false
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		runnerCalled = true
		return nil
	}
	svc, _ := newActionTestService(t, runner)

	err := svc.StreamProjectLogs(context.Background(), "missing", ProjectLogOptions{}, io.Discard)
	if !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("err = %v, want ErrProjectNotFound", err)
	}
	if runnerCalled {
		t.Fatal("command runner invoked for missing project")
	}
}

func TestStreamProjectLogsPropagatesContextCancellation(t *testing.T) {
	started := make(chan struct{})
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	svc, _ := newActionTestService(t, runner, "demo")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- svc.StreamProjectLogs(ctx, "demo", ProjectLogOptions{Follow: true}, io.Discard)
	}()
	<-started
	cancel()

	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
