package netrules

import (
	"net/netip"
	"slices"
	"strings"
)

// The network of a VM's own namespace. Every VM has the same addresses: no
// namespace sees another.
//
//	guest eth0 ── tap0 ┄ the rules ┄ up0 ── pasta ── the host's connections
const (
	TapName   = "tap0"
	TapAddr   = "10.200.0.1/30"
	GuestAddr = "10.200.0.2"
	UpName    = "up0"
	UpAddr    = "10.201.0.2/24"
	UpGateway = "10.201.0.1"
)

// Sysctls are the settings of a VM's namespace, by their path below /proc/sys.
var Sysctls = map[string]string{
	"net/ipv4/ip_forward": "1",
	// The kernel would send a guest only one refusal a second. The rest of its
	// attempts would then wait for nothing.
	"net/ipv4/icmp_ratelimit": "0",
}

// Ruleset is the nftables ruleset of a VM's namespace. hostNets are the
// networks that the host is in, each with the host's address in it. The public
// ones are refused too: some networks give everyone in them a public address,
// and the host's own is among them.
//
// What is not allowed is refused and not dropped, so that programs in the guest
// fail at once instead of waiting.
func Ruleset(hostNets []netip.Prefix) string {
	blocked := make([]string, len(Blocked))
	for i, p := range Blocked {
		blocked[i] = p.String()
	}
	var host []string
	for _, n := range hostNets {
		if n.Addr().Is4() && !IsBlocked(n.Addr()) {
			host = append(host, n.Masked().String())
		}
	}
	slices.Sort(host)
	return strings.NewReplacer(
		"BLOCKED", elements(blocked),
		"HOST", elements(slices.Compact(host)),
		"TAP", TapName, "UP", UpName, "GUEST", GuestAddr,
	).Replace(ruleset)
}

// elements is the line that fills a set. nft does not take an empty one.
func elements(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return "elements = { " + strings.Join(list, ", ") + " }"
}

const ruleset = `table inet brig {
	set blocked {
		type ipv4_addr
		flags interval
		BLOCKED
	}
	set host {
		type ipv4_addr
		flags interval
		auto-merge
		HOST
	}
	chain refuse {
		meta l4proto tcp reject with tcp reset
		reject with icmpx type admin-prohibited
	}
	chain forward {
		type filter hook forward priority filter; policy drop;
		ct state established,related accept
		iifname != "TAP" drop
		meta nfproto ipv6 goto refuse
		ip saddr != GUEST drop
		ip daddr @blocked goto refuse
		ip daddr @host goto refuse
		oifname "UP" accept
	}
	chain input {
		type filter hook input priority filter; policy drop;
		iifname "TAP" ip saddr GUEST goto refuse
	}
	chain output {
		# Firecracker runs in this namespace. If a guest breaks out into it, its
		# own connections end here: only the refusals above may leave. Through
		# the tap device it can still send what its guest could, and no more.
		type filter hook output priority filter; policy drop;
		tcp flags & rst == rst accept
		icmp type destination-unreachable accept
	}
	chain postrouting {
		type nat hook postrouting priority srcnat;
		oifname "UP" masquerade
	}
}
`
