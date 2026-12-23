package ratelimit

import "testing"

func TestNetworkOf(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		in, want string
	}{
		"ipv4 stays per address":            {"203.0.113.7", "203.0.113.7"},
		"ipv6 collapses to its /64":         {"2001:db8:1:2:aaaa:bbbb:cccc:dddd", "2001:db8:1:2::/64"},
		"another host in the same /64":      {"2001:db8:1:2::1", "2001:db8:1:2::/64"},
		"a different /64 is another client": {"2001:db8:1:3::1", "2001:db8:1:3::/64"},
		"ipv4-mapped ipv6 is the ipv4 host": {"::ffff:203.0.113.7", "203.0.113.7"},
		"zone is ignored":                   {"fe80::1%eth0", "fe80::/64"},
		"loopback":                          {"::1", "::/64"},
		"not an address is kept":            {"unknown", "unknown"},
		"empty is kept":                     {"", ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := NetworkOf(tc.in); got != tc.want {
				t.Fatalf("NetworkOf(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
