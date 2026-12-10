package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Docker runs the docker CLI (the console's container has the box's docker socket).
type Docker interface {
	// Run runs `docker args...`; each output line goes to log (may be nil). Returns all output.
	Run(ctx context.Context, log func(string), args ...string) (string, error)
}

type CLI struct{ Bin string }

func (c CLI) Run(ctx context.Context, log func(string), args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	var buf bytes.Buffer
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			mu.Lock()
			buf.WriteString(line + "\n")
			mu.Unlock()
			if log != nil {
				log(line)
			}
		}
	}()
	err := cmd.Run()
	pw.Close()
	<-done
	return strings.TrimSpace(buf.String()), err
}

// composeArgs are the arguments that address a tenant's stack.
func composeArgs(slug, dir string, args ...string) []string {
	sd := filepath.Join(dir, "stack")
	base := []string{"compose", "-p", Project(slug), "-f", filepath.Join(sd, "docker-compose.yml"),
		"--env-file", filepath.Join(sd, ".env")}
	return append(base, args...)
}
