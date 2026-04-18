package main

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// StartPTY starts a command inside a PTY. It sets the user's terminal to raw mode
// (if stdin is a terminal), forwards stdin/stdout, tees output to the ring buffer,
// and handles resize signals. It blocks until the child process exits.
func StartPTY(argv []string, output *RingBuf) (exitCode int, err error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = os.Environ()

	ptmx, err := pty.Start(cmd)
	if err != nil {
		return -1, err
	}
	defer ptmx.Close()

	stdinFd := int(os.Stdin.Fd())
	isTTY := term.IsTerminal(stdinFd)

	if isTTY {
		// handle terminal resize
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGWINCH)
		go func() {
			for range ch {
				pty.InheritSize(os.Stdin, ptmx)
			}
		}()
		ch <- syscall.SIGWINCH // initial size sync
		defer func() {
			signal.Stop(ch)
			close(ch)
		}()

		// set user terminal to raw mode
		oldState, err := term.MakeRaw(stdinFd)
		if err != nil {
			return -1, err
		}
		defer term.Restore(stdinFd, oldState)
	}

	// stdin -> PTY (user input to agent)
	go func() {
		io.Copy(ptmx, os.Stdin)
	}()

	// PTY -> stdout + ring buffer (agent output to user + capture)
	tee := io.MultiWriter(os.Stdout, output)
	go func() {
		io.Copy(tee, ptmx)
	}()

	// wait for child
	waitErr := cmd.Wait()

	if waitErr != nil {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			return exitErr.ExitCode(), nil
		}
		return -1, waitErr
	}
	return 0, nil
}
