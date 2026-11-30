package tcp

import (
	"context"
	"net"
	"time"

	"github.com/sekret01/sekret_go_proxy/internal/core"
	"github.com/sekret01/sekret_go_proxy/internal/transports"
)

const (
	tName = "tcp"
)

type TcpTransport struct{}

func (t *TcpTransport) Listen(address string) (net.Listener, error) {
	listener, err := net.Listen("tcp", address)
	return listener, err
}

func (t *TcpTransport) Dial(address string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, err := d.DialContext(ctx, "tcp", address)
	return conn, err
}

func newTcpTransport() (core.Transport, error) {
	tcpTrancport := TcpTransport{}
	return &tcpTrancport, nil
}

func init() {
	transports.Registrate(tName, newTcpTransport)
}
