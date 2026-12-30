package host

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"
)

// File 3 carries network frames. File 4 is a separate, private stream used
// only by the supervisor. No guest-controlled UART output is trusted here.
func controlPair() (net.Conn, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	local := os.NewFile(uintptr(fds[0]), "supervisor")
	remote := os.NewFile(uintptr(fds[1]), "minnow-control")
	defer local.Close()
	c, err := net.FileConn(local)
	if err != nil {
		remote.Close()
		return nil, nil, err
	}
	return c, remote, nil
}

// Called with the lifecycle lock held. A timeout or unexpected ack leaves the
// CPU state unknown, so the caller must terminate the process before reuse.
func confirm(c net.Conn, command byte, timeout time.Duration) error {
	if err := c.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	if command != 'R' {
		if _, err := c.Write([]byte{command}); err != nil {
			return err
		}
	}
	var ack [1]byte
	if _, err := io.ReadFull(c, ack[:]); err != nil {
		return fmt.Errorf("waiting for %c: %w", command, err)
	}
	if ack[0] != command {
		return errors.New("unexpected VM acknowledgement")
	}
	return nil
}
