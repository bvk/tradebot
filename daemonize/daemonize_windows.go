// Copyright (c) 2023 BVK Chaitanya

//go:build windows

package daemonize

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// Daemonize implements the same parent/child health-check contract on Windows
// without Unix-only session or SIGCHLD APIs. The child receives its own process
// group and runs with no visible console window.
func Daemonize(ctx context.Context, envkey string, check HealthChecker) error {
	if envkey == "" {
		return os.ErrInvalid
	}
	if os.Getenv(envkey) == "" {
		if err := daemonizeParent(ctx, envkey, check); err != nil {
			return err
		}
		os.Exit(0)
	}
	if err := daemonizeChild(envkey); err != nil {
		os.Exit(1)
	}
	return nil
}

func daemonizeParent(ctx context.Context, envkey string, check HealthChecker) (status error) {
	binary, err := exec.LookPath(os.Args[0])
	if err != nil {
		return fmt.Errorf("failed to lookup binary: %w", err)
	}
	binaryPath, err := filepath.Abs(binary)
	if err != nil {
		return fmt.Errorf("could not determine absolute path for binary: %w", err)
	}
	attr := &os.ProcAttr{
		Env: []string{
			fmt.Sprintf("PATH=%s", os.Getenv("PATH")),
			fmt.Sprintf("SystemRoot=%s", os.Getenv("SystemRoot")),
			fmt.Sprintf("USERPROFILE=%s", os.Getenv("USERPROFILE")),
			fmt.Sprintf("%s=%d", envkey, os.Getpid()),
		},
		Sys: &syscall.SysProcAttr{
			CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
			HideWindow:    true,
		},
	}
	proc, err := os.StartProcess(binaryPath, os.Args, attr)
	if err != nil {
		return fmt.Errorf("failed to start process: %w", err)
	}
	defer func() {
		if status != nil {
			if _, err := proc.Wait(); err != nil {
				log.Printf("could not wait for child process cleanup (ignored): %v", err)
			}
		}
	}()
	if check != nil {
		if _, err := retryCheck(ctx, proc, check); err != nil {
			return fmt.Errorf("background process isn't initialized: %w", err)
		}
	}
	return nil
}

func daemonizeChild(envkey string) error {
	if fmt.Sprintf("%d", os.Getppid()) != os.Getenv(envkey) {
		return fmt.Errorf("parent pid in the environment key is unexpected")
	}
	os.Setenv(envkey, "")
	log.SetOutput(io.Discard)
	return nil
}
