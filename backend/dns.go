package main

import (
	"context"
	"encoding/hex"
	"net"
	"os"
	"strings"
)

// The Kindle can leave /etc/resolv.conf without name servers while Wi-Fi works.
// Go then asks the Kindle itself and every request fails with "connection refused".
func init() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: dialDNS}
}

func dialDNS(ctx context.Context, network, address string) (net.Conn, error) {
	conf, _ := os.ReadFile("/etc/resolv.conf")
	routes, _ := os.ReadFile("/proc/net/route")
	var d net.Dialer
	return d.DialContext(ctx, network, dnsServer(address, string(conf), string(routes)))
}

// dnsServer keeps the configured server and only falls back to the router
// when there is none, so a deliberate local resolver still works.
func dnsServer(address, conf, routes string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return address
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return address
	}
	for _, line := range strings.Split(conf, "\n") {
		if f := strings.Fields(line); len(f) > 1 && f[0] == "nameserver" && net.ParseIP(f[1]) != nil {
			return address
		}
	}
	if gw := defaultGateway(routes); gw != "" {
		return net.JoinHostPort(gw, port)
	}
	return address
}

// defaultGateway reads the IPv4 default route from /proc/net/route, where
// addresses are little-endian hexadecimal.
func defaultGateway(routes string) string {
	for _, line := range strings.Split(routes, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(f[2])
		if err != nil || len(b) != 4 || f[2] == "00000000" {
			continue
		}
		return net.IPv4(b[3], b[2], b[1], b[0]).String()
	}
	return ""
}
