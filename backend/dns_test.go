package main

import "testing"

func TestDNSServer(t *testing.T) {
	const routes = "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"wlan0\t0001A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n" +
		"wlan0\t00000000\tFE01A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"
	for _, c := range []struct{ name, address, conf, routes, want string }{
		{"empty file", "[::1]:53", "", routes, "192.168.1.254:53"},
		{"no name servers", "127.0.0.1:53", "# comment\nsearch lan\n", routes, "192.168.1.254:53"},
		{"configured server", "9.9.9.9:53", "nameserver 9.9.9.9\n", routes, "9.9.9.9:53"},
		{"configured IPv6 server", "[fe80::1%wlan0]:53", "nameserver fe80::1%wlan0\n", routes, "[fe80::1%wlan0]:53"},
		{"deliberate local server", "127.0.0.1:53", "nameserver 127.0.0.1\n", routes, "127.0.0.1:53"},
		{"no Wi-Fi", "127.0.0.1:53", "", "Iface\tDestination\n", "127.0.0.1:53"},
		{"broken route", "127.0.0.1:53", "", "wlan0\t00000000\tZZ\t0003\t0\t0\t0\t00000000\n", "127.0.0.1:53"},
	} {
		if got := dnsServer(c.address, c.conf, c.routes); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
