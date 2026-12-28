package doctor

import "testing"

func TestIsFakeIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"198.18.0.96", true},
		{"198.19.255.1", true},
		{"2001:2::5a", true},
		{"fc00::1", true},
		{"fdfe:dcba:9876::1", true}, // sing-box IPv6 Fake-IP (fc00::/7)
		{"59.110.156.10", false},
		{"2400:3200::1", false},
	}
	for _, tc := range cases {
		if got := isFakeIP(tc.ip); got != tc.want {
			t.Errorf("isFakeIP(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestParseHostPortInput(t *testing.T) {
	h, p, exp := parseHostPortInput("example.com:25566", 0)
	if h != "example.com" || p != 25566 || !exp {
		t.Fatalf("got (%q, %d, %v), want (example.com, 25566, true)", h, p, exp)
	}

	h2, p2, exp2 := parseHostPortInput("example.com", 0)
	if h2 != "example.com" || p2 != 0 || exp2 {
		t.Fatalf("got (%q, %d, %v), want (example.com, 0, false)", h2, p2, exp2)
	}

	h3, p3, exp3 := parseHostPortInput("example.com:25566", 25577)
	if h3 != "example.com" || p3 != 25577 || !exp3 {
		t.Fatalf("got (%q, %d, %v), want (example.com, 25577, true)", h3, p3, exp3)
	}
}

func TestNormalizeISPFamily(t *testing.T) {
	if got := normalizeISPFamily("China Mobile", "AS9808"); got != "中国移动" {
		t.Errorf("got %q, want 中国移动", got)
	}
	if got := normalizeISPFamily("Hangzhou Alibaba Advertising Co", "AS37963"); got != "阿里云 BGP" {
		t.Errorf("got %q, want 阿里云 BGP", got)
	}
	if got := normalizeISPFamily("Chinanet", "AS4134"); got != "中国电信" {
		t.Errorf("got %q, want 中国电信", got)
	}
}

func TestIsFragNeededOutput(t *testing.T) {
	if !isFragNeededOutput([]byte("Packet needs to be fragmented but DF set.")) {
		t.Error("expected English DF message to match")
	}
	if !isFragNeededOutput(append([]byte("need "), gbkFragBytes...)) {
		t.Error("expected GBK 拆分 bytes to match")
	}
	if isFragNeededOutput([]byte("Request timed out.")) {
		t.Error("plain timeout must not match frag_needed")
	}
}

func TestNormalizeRegionName(t *testing.T) {
	if normalizeRegionName("河北省") != normalizeRegionName("河北") {
		t.Error("河北省 and 河北 should match")
	}
	if normalizeRegionName("北京市") != "北京" {
		t.Errorf("got %q, want 北京", normalizeRegionName("北京市"))
	}
	if normalizeRegionName("广西壮族自治区") != "广西" {
		t.Errorf("got %q, want 广西", normalizeRegionName("广西壮族自治区"))
	}
}

func TestStripMCFormatting(t *testing.T) {
	if got := stripMCFormatting("§4§lMaintenance §r1.21"); got != "Maintenance 1.21" {
		t.Errorf("got %q, want %q", got, "Maintenance 1.21")
	}
}
