package main

import (
	"bytes"
	"net"
	"os"
	"strconv"
	"time"
)

var a2sInfoQuery = []byte("\xff\xff\xff\xffTSource Engine Query\x00")

// runHealthcheck polls local HLDS via A2S_INFO UDP. Returns 0 when healthy
// or when the server was intentionally stopped from the Start Dedicated Server UI.
func runHealthcheck(port int, stoppedMarker string) int {
	if _, err := os.Stat(stoppedMarker); err == nil {
		return 0
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn, err := net.DialTimeout("udp4", addr, 3*time.Second)
	if err != nil {
		return 1
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write(a2sInfoQuery); err != nil {
		return 1
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil || n < 4 || !bytes.Equal(buf[:4], []byte{0xff, 0xff, 0xff, 0xff}) {
		return 1
	}
	return 0
}
