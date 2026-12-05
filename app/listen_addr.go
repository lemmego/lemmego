package app

import (
	"net"
	"strconv"
	"strings"
)

func listenAddress(host string, port int) string {
	return net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port))
}
