package executor

import (
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"
	"time"
)

func isPeerClosedReadError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET)
}

func startBlackholeSOCKS5GreetingProxy(t *testing.T) (addr string, greetingRead <-chan struct{}, serverDone <-chan error) {
	t.Helper()

	listener, errListen := net.Listen("tcp", "127.0.0.1:0")
	if errListen != nil {
		t.Fatalf("net.Listen() error = %v", errListen)
	}

	greetingCh := make(chan struct{})
	doneCh := make(chan error, 1)
	stopServer := make(chan struct{})

	t.Cleanup(func() {
		close(stopServer)
		_ = listener.Close()
	})

	go func() {
		conn, errAccept := listener.Accept()
		if errAccept != nil {
			doneCh <- errAccept
			return
		}
		defer func() { _ = conn.Close() }()
		go func() {
			<-stopServer
			_ = conn.Close()
		}()
		if errDeadline := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); errDeadline != nil {
			doneCh <- errDeadline
			return
		}
		var greeting [3]byte
		if _, errRead := io.ReadFull(conn, greeting[:]); errRead != nil {
			doneCh <- errRead
			return
		}
		if greeting != [3]byte{0x05, 0x01, 0x00} {
			doneCh <- fmt.Errorf("unexpected SOCKS5 greeting: %x", greeting)
			return
		}
		close(greetingCh)
		var buf [1]byte
		_, errEOF := conn.Read(buf[:])
		doneCh <- errEOF
	}()

	return listener.Addr().String(), greetingCh, doneCh
}
