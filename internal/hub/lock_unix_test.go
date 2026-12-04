//go:build unix && !solaris && !aix

package hub

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Scenario: Registering while another board is removed
func TestRegisterDuringUnregisterIsKept(t *testing.T) {
	registry := filepath.Join(t.TempDir(), "kban", "boards")
	p, q := "/p/TODO.json", "/q/TODO.json"
	if err := register(registry, p); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	beforeRename = func() {
		beforeRename = func() {}
		go func() { done <- register(registry, q) }()
		time.Sleep(100 * time.Millisecond) // register would append to the file the rename replaces
	}
	t.Cleanup(func() { beforeRename = func() {} })
	if err := unregister(registry, func(line string) bool { return line == p }); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the registration landing during the removal never finished")
	}
	if src, _ := os.ReadFile(registry); string(src) != q+"\n" {
		t.Errorf("registry = %q, want only the new registration", src)
	}
}

func TestRegisterWaitsForAnotherProcessHoldingTheLock(t *testing.T) {
	if registry := os.Getenv("KBAN_TEST_HOLD_LOCK"); registry != "" {
		unlock, err := lockRegistry(registry)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("locked")
		io.ReadAll(os.Stdin) //nolint:errcheck // Holds the lock until the parent closes stdin or dies.
		unlock()
		os.Exit(0)
	}
	registry := filepath.Join(t.TempDir(), "kban", "boards")
	child := exec.Command(os.Args[0], "-test.run=^TestRegisterWaitsForAnotherProcessHoldingTheLock$")
	child.Env = append(os.Environ(), "KBAN_TEST_HOLD_LOCK="+registry)
	stdin, _ := child.StdinPipe()
	stdout, _ := child.StdoutPipe()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); child.Wait() }) //nolint:errcheck // The child exits once stdin closes.
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "locked\n" {
		t.Fatalf("child said %q, want locked", line)
	}
	done := make(chan error, 1)
	go func() { done <- register(registry, "/q/TODO.json") }()
	select {
	case err := <-done:
		t.Fatalf("register returned (%v) while another process held the lock", err)
	case <-time.After(200 * time.Millisecond):
	}
	stdin.Close() //nolint:errcheck // Releases the child's lock.
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("register never returned after the lock was released")
	}
	if src, _ := os.ReadFile(registry); string(src) != "/q/TODO.json\n" {
		t.Errorf("registry = %q, want the registration", src)
	}
}
