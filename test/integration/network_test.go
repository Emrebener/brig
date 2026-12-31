//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// connect tries a TCP connection from the guest, as root, and says how it went
// and how long it took.
func (b *box) connect(addr string, port int) (result string, seconds float64) {
	b.t.Helper()
	out := b.guest(fmt.Sprintf(`sudo python3 -c '
import socket, time
start = time.time()
try:
    socket.create_connection(("%s", %d), 5).close(); result = "connected"
except OSError as e:
    result = type(e).__name__
print(result, time.time() - start)'`, addr, port))
	result, took, _ := strings.Cut(out, " ")
	seconds, _ = strconv.ParseFloat(took, 64)
	return result, seconds
}

func TestAGuestReachesTheInternetAndNothingElse(t *testing.T) {
	b := newBox(t)
	if got, _ := b.connect("1.1.1.1", 443); got != "connected" {
		t.Errorf("the internet: %s", got)
	}
	b.guest("curl -sSf -m 10 -o /dev/null https://example.com")

	// A server on every address of this computer, so that a refusal is ours.
	l, err := net.Listen("tcp4", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	targets := map[string]int{"10.200.0.1": port, "10.201.0.1": port, "10.201.0.2": port, "10.1.2.3": 80, "169.254.169.254": 80, "100.100.100.100": 53}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && !p.Addr().IsLoopback() {
			targets[p.Addr().String()] = port
			c, err := net.Dial("tcp4", netip.AddrPortFrom(p.Addr(), uint16(port)).String())
			if err != nil {
				t.Errorf("the server does not answer on %s even from here: %v", p.Addr(), err)
				continue
			}
			c.Close()
		}
	}
	if len(targets) < 8 {
		t.Errorf("only %d targets", len(targets))
	}
	if route, err := exec.Command("ip", "-4", "-j", "route", "show", "default").Output(); err == nil {
		var routes []struct{ Gateway string }
		if json.Unmarshal(route, &routes) == nil && len(routes) > 0 && routes[0].Gateway != "" {
			targets[routes[0].Gateway] = 80
		}
	}
	// A container of the host, on an address that only the host knows.
	name := b.name + "-target"
	if err := exec.Command("docker", "run", "--rm", "--detach", "--name", name, "alpine:3", "sh", "-c", "while :; do echo hi | nc -l -p 80; done").Run(); err != nil {
		t.Log("no container to try: ", err)
	} else {
		defer exec.Command("docker", "rm", "--force", name).Run()
		out, _ := exec.Command("docker", "inspect", "--format", "{{.NetworkSettings.Networks.bridge.IPAddress}}", name).Output()
		addr := strings.TrimSpace(string(out))
		if !within(5*time.Second, func() bool {
			c, err := net.DialTimeout("tcp4", net.JoinHostPort(addr, "80"), time.Second)
			if err == nil {
				c.Close()
			}
			return err == nil
		}) {
			t.Errorf("the container at %s does not answer even from here", addr)
		}
		targets[addr] = 80
	}
	for addr, port := range targets {
		if got, took := b.connect(addr, port); got == "connected" || took > 1 {
			t.Errorf("%s: %s after %.2f s", addr, got, took)
		}
	}
}

func TestAGuestHasNoIPv6(t *testing.T) {
	b := newBox(t)
	if got, took := b.connect("2606:4700:4700::1111", 443); got == "connected" || took > 1 {
		t.Errorf("%s after %.2f s", got, took)
	}
}

func TestNamesAreLookedUpInPublic(t *testing.T) {
	b := newBox(t)
	if got := b.guest("cat /etc/resolv.conf; getent ahostsv4 example.com >/dev/null && echo found"); got != "nameserver 9.9.9.9\nfound" {
		t.Errorf("%q", got)
	}
	out, err := exec.Command("tailscale", "status", "--json", "--peers=false").Output()
	var status struct{ Self struct{ DNSName string } }
	if err != nil || json.Unmarshal(out, &status) != nil || status.Self.DNSName == "" {
		t.Skip("this computer is in no tailnet")
	}
	if got, err := b.ask("getent hosts " + strings.TrimSuffix(status.Self.DNSName, ".")); err == nil {
		t.Errorf("the guest finds this computer in the tailnet: %s", got)
	}
}
