// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package codexapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCodexAppLifecycleProcess(t *testing.T) {
	mode := os.Getenv("AGENTKIT_CODEX_APP_LIFECYCLE_HELPER")
	if mode == "" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		var request rpcMessage
		if json.Unmarshal(scan.Bytes(), &request) != nil {
			os.Exit(4)
		}
		switch request.Method {
		case "initialize":
			fmt.Printf("{\"id\":%s,\"result\":{}}\n", request.ID)
		case "test/info":
			cwd, _ := os.Getwd()
			raw, _ := json.Marshal(map[string]any{"cwd": cwd, "args": os.Args[3:]})
			fmt.Printf("{\"id\":%s,\"result\":%s}\n", request.ID, raw)
		case "test/reject":
			fmt.Printf("{\"id\":%s,\"error\":{\"code\":-32600,\"message\":\"no active turn to steer\"}}\n", request.ID)
		case "test/flood":
			for i := 0; i < 600; i++ {
				fmt.Println(`{"method":"test/event","params":{}}`)
			}
		case "test/pauseInput":
			fmt.Printf("{\"id\":%s,\"result\":{}}\n", request.ID)
			// Leave both process and stdout alive while never draining stdin.
			time.Sleep(time.Minute)
			os.Exit(0)
		}
	}
	switch mode {
	case "fail":
		os.Exit(3)
	case "stall":
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

type observedInput struct {
	io.WriteCloser
	entered chan struct{}
	once    sync.Once
}

func (input *observedInput) Write(data []byte) (int, error) {
	input.once.Do(func() { close(input.entered) })
	return input.WriteCloser.Write(data)
}

func backpressuredClient(t *testing.T) (*Client, chan error) {
	t.Helper()
	client, _ := lifecycleClient(t, "clean")
	if err := client.Request(context.Background(), "test/pauseInput", nil, nil); err != nil {
		t.Fatal(err)
	}
	input := &observedInput{WriteCloser: client.stdin, entered: make(chan struct{})}
	client.stdin = input
	written := make(chan error, 1)
	go func() { written <- client.Notify("test/blocked", strings.Repeat("x", 4<<20)) }()
	select {
	case <-input.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("write never entered pipe")
	}
	select {
	case err := <-written:
		t.Fatalf("pipe did not apply backpressure: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	return client, written
}

func TestCloseInterruptsBackpressuredWriter(t *testing.T) {
	for _, graceful := range []bool{false, true} {
		t.Run(fmt.Sprintf("graceful=%v", graceful), func(t *testing.T) {
			client, written := backpressuredClient(t)
			closed := make(chan error, 1)
			go func() {
				if graceful {
					ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
					defer cancel()
					closed <- client.CloseGracefully(ctx)
				} else {
					closed <- client.Close()
				}
			}()
			select {
			case err := <-closed:
				if graceful && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("graceful close did not report forced exit: %v", err)
				}
			case <-time.After(2 * time.Second):
				_ = client.cmd.Process.Kill() // only the owned fixture; release a broken implementation
				<-closed
				t.Fatal("close waited for the blocked stdin writer")
			}
			select {
			case err := <-written:
				if err == nil {
					t.Fatal("blocked write succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("writer remained blocked")
			}
			select {
			case <-client.Done():
			default:
				t.Fatal("owned fixture is still running")
			}
		})
	}
}

func TestRequestDeadlineInterruptsBackpressuredWriteAndWriterQueue(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprintf("queued=%v", queued), func(t *testing.T) {
			var client *Client
			var written chan error
			var input *observedInput
			var ctx context.Context
			var cancel context.CancelFunc
			var params any
			wantError := context.DeadlineExceeded
			if queued {
				client, written = backpressuredClient(t)
				// The previous writer has already entered the pipe. A small
				// request keeps this deadline about the occupied writer queue,
				// not the CPU time needed to serialize a multi-megabyte payload.
			} else {
				client, _ = lifecycleClient(t, "clean")
				if err := client.Request(context.Background(), "test/pauseInput", nil, nil); err != nil {
					t.Fatal(err)
				}
				input = &observedInput{WriteCloser: client.stdin, entered: make(chan struct{})}
				client.stdin = input
				ctx, cancel = context.WithCancel(context.Background())
				params = strings.Repeat("x", 4<<20)
				wantError = context.Canceled
			}
			defer func() {
				if cancel != nil {
					cancel()
				}
			}()
			done := make(chan error, 1)
			go func() {
				requestContext := ctx
				if queued {
					// Do not spend the deadline waiting for this goroutine to
					// be scheduled on a busy native runner.
					var stop context.CancelFunc
					requestContext, stop = context.WithTimeout(context.Background(), 100*time.Millisecond)
					defer stop()
				}
				done <- client.Request(requestContext, "test/blockedRequest", params, nil)
			}()
			if input != nil {
				select {
				case <-input.entered:
				case <-time.After(2 * time.Second):
					t.Fatal("request never entered the pipe")
				}
				select {
				case err := <-done:
					t.Fatalf("request pipe did not apply backpressure: %v", err)
				case <-time.After(50 * time.Millisecond):
				}
				// Only cancel once the partial-stream condition under test is
				// established. An expired deadline during JSON encoding has not
				// written a partial stream and must not be mistaken for this case.
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, wantError) {
					t.Fatalf("request cancellation: got %v, want %v", err, wantError)
				}
			case <-time.After(2 * time.Second):
				_ = client.cmd.Process.Kill()
				<-done
				t.Fatal("request ignored cancellation while writing")
			}
			if written != nil {
				select {
				case <-written:
				case <-time.After(time.Second):
					t.Fatal("queued cancellation left previous write blocked")
				}
			}
			if err := client.Notify("test/no-more-input", nil); !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("canceled partial stream remained writable: %v", err)
			}
		})
	}
}

type countedInput struct {
	io.WriteCloser
	writes atomic.Int32
}

func (input *countedInput) Write(data []byte) (int, error) {
	input.writes.Add(1)
	return input.WriteCloser.Write(data)
}

type cancelOnMarshal struct{ cancel context.CancelFunc }

func (value cancelOnMarshal) MarshalJSON() ([]byte, error) {
	value.cancel()
	return []byte(`{}`), nil
}

func TestRequestCancellationDuringMarshalWritesNothingAndKeepsStreamUsable(t *testing.T) {
	client, _ := lifecycleClient(t, "clean")
	input := &countedInput{WriteCloser: client.stdin}
	client.stdin = input
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := client.Request(ctx, "test/not-sent", cancelOnMarshal{cancel}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("request cancellation during encoding: %v", err)
	}
	if writes := input.writes.Load(); writes != 0 {
		t.Fatalf("canceled encoded request wrote %d frames", writes)
	}
	if err := client.Request(context.Background(), "test/info", nil, nil); err != nil {
		t.Fatalf("request canceled before writing closed the intact stream: %v", err)
	}
}

func lifecycleClient(t *testing.T, mode string) (*Client, string) {
	t.Helper()
	cwd := t.TempDir()
	client, err := StartWithOptions(context.Background(), "test-codex", ClientInfo{Name: "test"}, StartOptions{
		Cwd: cwd, Args: []string{"--disable", "shell_tool"},
		Command: func(_ string, args ...string) *exec.Cmd {
			cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCodexAppLifecycleProcess$", "--"}, args...)...)
			cmd.Env = append(os.Environ(), "AGENTKIT_CODEX_APP_LIFECYCLE_HELPER="+mode)
			return cmd
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, cwd
}

// macOS may resolve a temporary path under /var to /private/var in a
// child process. Check directory identity while still rejecting other paths.
func sameWorkingDirectory(want, got string) bool {
	expected, err := os.Stat(want)
	if err != nil || !expected.IsDir() {
		return false
	}
	actual, err := os.Stat(got)
	return err == nil && os.SameFile(expected, actual)
}

func TestWorkingDirectoryIdentity(t *testing.T) {
	dir := t.TempDir()
	if !sameWorkingDirectory(dir, dir) || sameWorkingDirectory(dir, t.TempDir()) ||
		sameWorkingDirectory(dir, filepath.Join(dir, "missing")) {
		t.Fatal("working directory identity check failed")
	}
	t.Run("alias", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		if !sameWorkingDirectory(alias, dir) {
			t.Fatal("resolved directory does not match its symlink")
		}
	})
}

func TestStartOptionsAndTypedRPCRejection(t *testing.T) {
	client, cwd := lifecycleClient(t, "clean")
	var info struct {
		Cwd  string   `json:"cwd"`
		Args []string `json:"args"`
	}
	if err := client.Request(context.Background(), "test/info", nil, &info); err != nil {
		t.Fatal(err)
	}
	if !sameWorkingDirectory(cwd, info.Cwd) || !reflect.DeepEqual(info.Args, []string{"app-server", "--listen", "stdio://", "--disable", "shell_tool"}) {
		t.Fatalf("process options: %+v", info)
	}
	err := client.Request(context.Background(), "test/reject", nil, nil)
	var rejected *RPCError
	if !errors.As(err, &rejected) || rejected.Code != -32600 || err.Error() != "app-server error -32600: no active turn to steer" {
		t.Fatalf("RPC rejection: %T %v", err, err)
	}
}

func TestCloseGracefullyDrainsOutputAndProvesExit(t *testing.T) {
	client, _ := lifecycleClient(t, "clean")
	if err := client.Notify("test/flood", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.CloseGracefully(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.Request(context.Background(), "test/info", nil, nil); err == nil {
		t.Fatal("closed process accepted a request")
	}
}

func TestCloseGracefullyRejectsFailureAndForcedExit(t *testing.T) {
	for _, mode := range []string{"fail", "stall"} {
		t.Run(mode, func(t *testing.T) {
			client, _ := lifecycleClient(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			defer cancel()
			err := client.CloseGracefully(ctx)
			if err == nil || mode == "stall" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("%s: %v", mode, err)
			}
			select {
			case <-client.Done():
			default:
				t.Fatal("owned process is still running")
			}
		})
	}
}
