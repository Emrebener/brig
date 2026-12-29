package netrules

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func nets(list ...string) (out []netip.Prefix) {
	for _, a := range list {
		out = append(out, netip.MustParsePrefix(a))
	}
	return out
}

// Some networks give public addresses to everyone in them. The neighbours are a
// local network all the same.
func TestThePublicNetworksOfTheHostAreAddedToTheRules(t *testing.T) {
	got := Ruleset(nets("203.0.114.7/24", "203.0.114.9/28", "198.41.0.4/32", "192.168.1.20/24", "100.101.102.103/32", "2001:db8::1/64", "203.0.114.7/24"))
	host := regexp.MustCompile(`(?s)set host \{.*?elements = \{([^}]*)\}`).FindStringSubmatch(got)
	if host == nil || strings.TrimSpace(host[1]) != "198.41.0.4/32, 203.0.114.0/24, 203.0.114.0/28" {
		t.Errorf("the host set holds %q", host)
	}
	for _, p := range Blocked {
		if !strings.Contains(got, p.String()) {
			t.Errorf("%s is not in the rules", p)
		}
	}
}

// insideNamespace runs the calling test again as root of a new user and network
// namespace, and reports whether this is that second run.
func insideNamespace(t *testing.T) bool {
	t.Helper()
	if os.Getenv("BRIG_TEST_NAMESPACE") != "" {
		return true
	}
	for _, tool := range []string{"unshare", "nft", "ip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	if err := exec.Command("unshare", "-rn", "true").Run(); err != nil {
		t.Skip("this system does not let users make namespaces")
	}
	cmd := exec.Command("unshare", "-rn", os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), "BRIG_TEST_NAMESPACE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	return false
}

func load(t *testing.T, rules string) {
	t.Helper()
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nft refuses the rules: %v\n%s\n%s", err, out, rules)
	}
}

func TestNftAcceptsTheRules(t *testing.T) {
	if !insideNamespace(t) {
		return
	}
	load(t, Ruleset(nil))
	run(t, "nft delete table inet brig")
	load(t, Ruleset(nets("203.0.114.7/24", "203.0.114.9/28", "198.41.0.4/32")))
}

func run(t *testing.T, line string) {
	t.Helper()
	f := strings.Fields(line)
	if out, err := exec.Command(f[0], f[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", line, err, bytes.TrimSpace(out))
	}
}

// namespace is a further network namespace, with a process that holds it.
type namespace struct {
	fd  int
	pid int
}

func newNamespace(t *testing.T) namespace {
	t.Helper()
	cmd := exec.Command("unshare", "--net", "sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	own, _ := os.Readlink("/proc/self/ns/net")
	path := fmt.Sprintf("/proc/%d/ns/net", cmd.Process.Pid)
	for range 200 {
		if other, err := os.Readlink(path); err == nil && other != own {
			fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			return namespace{fd, cmd.Process.Pid}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no new namespace")
	return namespace{}
}

// do runs f on a thread that is in the namespace. Sockets stay where they were
// made, so they can be used from anywhere afterwards.
func (n namespace) do(t *testing.T, f func()) {
	t.Helper()
	done := make(chan error)
	go func() {
		runtime.LockOSThread() // never unlocked: the thread ends with the goroutine
		if err := unix.Setns(n.fd, unix.CLONE_NEWNET); err != nil {
			done <- err
			return
		}
		f()
		done <- nil
	}()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func (n namespace) run(t *testing.T, line string) {
	t.Helper()
	run(t, fmt.Sprintf("nsenter --net=/proc/%d/ns/net %s", n.pid, line))
}

// ask sends "ping" to addr and reports whether "pong" came back, and how long
// it took to know.
func ask(network, from, addr string) (error, time.Duration) {
	start := time.Now()
	d := net.Dialer{Timeout: 800 * time.Millisecond}
	if from != "" {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(from)}
	}
	c, err := d.Dial(network, addr)
	if err != nil {
		return err, time.Since(start)
	}
	defer c.Close()
	_ = c.SetDeadline(start.Add(800 * time.Millisecond))
	if _, err := c.Write([]byte("ping")); err != nil {
		return err, time.Since(start)
	}
	buf := make([]byte, 4)
	if _, err := c.Read(buf); err != nil {
		return err, time.Since(start)
	}
	if string(buf) != "pong" {
		return errors.New("a strange answer"), time.Since(start)
	}
	return nil, time.Since(start)
}

// TestWhatAVMCanReach puts the rules between a guest and a world that answers
// on every address, so that only the rules can be what stops a connection.
func TestWhatAVMCanReach(t *testing.T) {
	if !insideNamespace(t) {
		return
	}
	const hostPublic, neighbour = "203.0.114.7", "203.0.114.200"
	public := []string{"8.8.8.8", "93.184.215.14", "223.255.255.1"}
	refused := []string{
		"192.168.1.1", "100.100.100.100", "172.17.0.1", "172.31.255.254", "10.1.2.3", "169.254.169.254",
		"198.18.0.1", "192.0.2.1", hostPublic, neighbour, "10.200.0.1", "10.201.0.2", "10.201.0.1",
	}

	guest, world := newNamespace(t), newNamespace(t)
	run(t, "ip link set lo up")
	run(t, fmt.Sprintf("ip link add %s type veth peer name eth0 netns %d", TapName, guest.pid))
	run(t, fmt.Sprintf("ip link add %s type veth peer name out0 netns %d", UpName, world.pid))
	run(t, "ip addr add "+TapAddr+" dev "+TapName)
	run(t, "ip addr add "+UpAddr+" dev "+UpName)
	run(t, "ip -6 addr add 2001:db8:1::1/64 dev "+TapName+" nodad")
	run(t, "ip -6 addr add 2001:db8:2::1/64 dev "+UpName+" nodad")
	run(t, "ip link set "+TapName+" up")
	run(t, "ip link set "+UpName+" up")
	run(t, "ip route add default via "+UpGateway)
	run(t, "ip -6 route add default via 2001:db8:2::2")
	// IPv6 forwarding is not one of ours: with it on, only the rules stop IPv6.
	settings := map[string]string{"net/ipv6/conf/all/forwarding": "1"}
	maps.Copy(settings, Sysctls)
	for path, value := range settings {
		if err := os.WriteFile("/proc/sys/"+path, []byte(value), 0); err != nil {
			t.Fatal(err)
		}
	}
	guest.run(t, "ip addr add "+GuestAddr+"/30 dev eth0")
	guest.run(t, "ip addr add 10.9.9.9/32 dev lo")
	guest.run(t, "ip -6 addr add 2001:db8:1::2/64 dev eth0 nodad")
	guest.run(t, "ip link set eth0 up")
	guest.run(t, "ip link set lo up")
	guest.run(t, "ip route add default via 10.200.0.1")
	guest.run(t, "ip -6 route add default via 2001:db8:1::1")
	world.run(t, "ip addr add "+UpGateway+"/24 dev out0")
	world.run(t, "ip -6 addr add 2001:db8:2::2/64 dev out0 nodad")
	world.run(t, "ip -6 addr add 2001:db8:3::1/128 dev lo nodad")
	world.run(t, "ip link set out0 up")
	world.run(t, "ip link set lo up")
	world.run(t, "ip route add default via 10.201.0.2") // back to the guest when nothing masquerades
	world.run(t, "ip -6 route add default via 2001:db8:2::1")
	for _, a := range slices.Concat(public, refused) {
		if !strings.HasPrefix(a, "10.20") {
			world.run(t, "ip addr add "+a+"/32 dev lo")
		}
	}

	// A UDP server for each address, because an answer must come from the
	// address that was asked.
	serve := func(addrs ...string) {
		l, err := net.Listen("tcp", ":80")
		if err != nil {
			t.Error(err)
			return
		}
		t.Cleanup(func() { l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("pong"))
				c.Close()
			}
		}()
		for _, a := range addrs {
			u, err := net.ListenPacket("udp4", a+":53")
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(func() { u.Close() })
			go func() {
				buf := make([]byte, 16)
				for {
					_, from, err := u.ReadFrom(buf)
					if err != nil {
						return
					}
					_, _ = u.WriteTo([]byte("pong"), from)
				}
			}()
		}
	}
	const tap, up = "10.200.0.1", "10.201.0.2" // the VM's namespace itself
	world.do(t, func() {
		serve(slices.DeleteFunc(slices.Concat(public, refused), func(a string) bool { return a == tap || a == up })...)
	})
	serve(tap, up)

	// Without the rules everything answers. Otherwise a mistake in this set-up
	// would look like a firewall that works.
	run(t, "ip route add 10.9.9.9/32 via "+GuestAddr)
	guest.do(t, func() {
		answers := func(network, from, addr string) {
			var err error
			for range 5 { // the links need a moment
				if err, _ = ask(network, from, addr); err == nil {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
			t.Errorf("without the rules %s %s does not answer: %v", network, addr, err)
		}
		for _, a := range slices.Concat(public, refused) {
			answers("tcp", "", a+":80")
			answers("udp", "", a+":53")
		}
		answers("tcp", "10.9.9.9", "8.8.8.8:80")
		answers("tcp", "", "[2001:db8:3::1]:80")
	})
	if t.Failed() {
		return
	}

	load(t, Ruleset(nets(hostPublic+"/24")))

	guest.do(t, func() {
		for _, a := range public {
			if err, _ := ask("tcp", "", a+":80"); err != nil {
				t.Errorf("TCP to %s: %v", a, err)
			}
		}
		if err, _ := ask("udp", "", "8.8.8.8:53"); err != nil {
			t.Errorf("UDP to 8.8.8.8: %v", err)
		}
		for _, a := range refused {
			for _, to := range []struct{ network, port string }{{"tcp", ":80"}, {"udp", ":53"}} {
				err, took := ask(to.network, "", a+to.port)
				if err == nil {
					t.Errorf("%s to %s gets through", to.network, a)
				} else if took > 300*time.Millisecond {
					t.Errorf("%s to %s is not refused at once, but after %v: %v", to.network, a, took, err)
				}
			}
		}
		if err, _ := ask("tcp", "10.9.9.9", "8.8.8.8:80"); err == nil {
			t.Error("a packet with another source address gets through")
		}
		if err, _ := ask("tcp", "", "[2001:db8:3::1]:80"); err == nil {
			t.Error("IPv6 gets through")
		}
	})

	// Firecracker itself lives in this namespace. Broken out of, it must not
	// have more of a network than its guest.
	var wg sync.WaitGroup
	for _, a := range slices.Concat(public, refused[:10], []string{"[2001:db8:3::1]"}) {
		wg.Go(func() {
			if err, _ := ask("tcp", "", a+":80"); err == nil {
				t.Errorf("a process beside the VM reaches %s", a)
			}
		})
	}
	wg.Wait()
}
