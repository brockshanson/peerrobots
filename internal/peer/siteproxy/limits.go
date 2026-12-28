package siteproxy

import (
	"net"
	"net/netip"
	"sync"
)

type cappedListener struct {
	net.Listener
	slots chan struct{}
}

func newCappedListener(l net.Listener, limit int) *cappedListener {
	return &cappedListener{Listener: l, slots: make(chan struct{}, limit)}
}

func (l *cappedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.slots <- struct{}{}:
			capped := cappedConn{Conn: c, release: sync.OnceFunc(func() { <-l.slots })}
			if tcp, ok := c.(*net.TCPConn); ok {
				return &cappedTCP{cappedConn: capped, tcp: tcp}, nil
			}
			return &capped, nil
		default:
			_ = c.Close()
		}
	}
}

type cappedConn struct {
	net.Conn
	release func()
}

func (c *cappedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}

type cappedTCP struct {
	cappedConn
	tcp *net.TCPConn
}

func (c *cappedTCP) CloseWrite() error { return c.tcp.CloseWrite() }

func onNetwork(nearby []net.Addr, a netip.Addr) bool {
	ip := net.IP(a.Unmap().AsSlice())
	for _, n := range nearby {
		network, ok := n.(*net.IPNet)
		if !ok {
			continue
		}
		if ones, _ := network.Mask.Size(); network.IP.Equal(ip) || ones > 0 && network.Contains(ip) {
			return true
		}
	}
	return false
}
