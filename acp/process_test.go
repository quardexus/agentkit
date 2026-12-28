// SPDX-License-Identifier: BSD-3-Clause
// Copyright (c) 2026 Quardexus

package acp

import (
	"bufio"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

// An agent that starts a helper of its own; the helper keeps our pipe and a
// connection open until it is killed.
func TestHelperProcessTree(t *testing.T) {
	address := os.Getenv("ACP_TREE_TEST")
	if address == "" {
		return
	}
	if os.Getenv("ACP_TREE_HELPER") == "" {
		helper := exec.Command(os.Args[0], "-test.run=^TestHelperProcessTree$")
		helper.Env = append(os.Environ(), "ACP_TREE_HELPER=1")
		helper.Stdout, helper.Stderr = os.Stdout, os.Stderr
		if err := helper.Start(); err != nil {
			os.Exit(2)
		}
		time.Sleep(time.Minute)
	}
	conn, err := net.Dial("tcp", address)
	if err != nil {
		os.Exit(2)
	}
	_, _ = conn.Write([]byte("up\n"))
	time.Sleep(time.Minute)
	os.Exit(0)
}

func TestCloseEndsEverythingTheAgentStarted(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := Start(t.Context(), Options{Command: os.Args[0], Args: []string{"-test.run=^TestHelperProcessTree$"}, Env: map[string]string{"ACP_TREE_TEST": listener.Addr().String()}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	helper, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer helper.Close()
	reader := bufio.NewReader(helper)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { _ = client.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("Close waits for a process the agent left behind")
	}
	_ = helper.SetReadDeadline(time.Now().Add(20 * time.Second))
	if _, err := reader.ReadByte(); err == nil || os.IsTimeout(err) {
		t.Fatalf("the helper is still there: %v", err)
	}
}
