// Package tunnel carries independent proxy connections over a single Docker exec.
package tunnel

import (
	"io"
	"net"
)

type Pipe struct {
	io.ReadCloser
	io.WriteCloser
}

func (p Pipe) Close() error { p.WriteCloser.Close(); return p.ReadCloser.Close() }

func Join(a net.Conn, fromA io.Reader, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{})
	go func() { io.Copy(b, fromA); b.Close(); close(done) }()
	io.Copy(a, b)
	a.Close()
	<-done
}
