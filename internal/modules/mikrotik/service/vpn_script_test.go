package service

import (
	"encoding/pem"
	"regexp"
	"strings"
	"testing"

	"zyad.cloud/internal/modules/mikrotik/domain"
)

var testCAPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte(strings.Repeat("dummy certificate ", 20))}))

func scriptInput(major int, protocol domain.VPNProtocol) VPNScriptInput {
	in := VPNScriptInput{
		Major: major, Protocol: protocol, Endpoint: "vpn.example.test", PeerName: "r-0123456789abcdef0123",
		APIUser: "zyad-vpn-api", APIPassword: strings.Repeat("ab", 16), APIPort: 8728,
	}
	if protocol == domain.VPNWireGuard {
		in.Port, in.HubIP, in.Address = 51820, "198.18.64.1", "198.18.64.10"
		in.PrivateKey, in.HubPublicKey = strings.Repeat("P", 43)+"=", strings.Repeat("H", 43)+"="
		return in
	}
	in.Port, in.HubIP, in.Address = 1194, "198.18.0.1", "198.18.0.10"
	in.Password, in.CAPEM = strings.Repeat("cd", 16), testCAPEM
	return in
}

func mustRender(t *testing.T, in VPNScriptInput) string {
	t.Helper()
	s, err := RenderVPNScript(in)
	if err != nil {
		t.Fatalf("render %d/%s: %v", in.Major, in.Protocol, err)
	}
	return s
}

// allScripts returns every script a tenant can receive.
func allScripts(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"6/openvpn":   mustRender(t, scriptInput(6, domain.VPNOpenVPN)),
		"7/openvpn":   mustRender(t, scriptInput(7, domain.VPNOpenVPN)),
		"7/wireguard": mustRender(t, scriptInput(7, domain.VPNWireGuard)),
		"6/cleanup":   RenderVPNCleanupScript(6),
		"7/cleanup":   RenderVPNCleanupScript(7),
	}
}

func TestScriptNeverTouchesOwnerNetworking(t *testing.T) {
	for name, s := range allScripts(t) {
		if s == "" {
			t.Fatalf("%s: empty script", name)
		}
		for _, bad := range []string{"/ip route", "/ip firewall nat", "/ip dns", "/ppp", "zyad-managed", "add-default-route=yes"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s: must not contain %q", name, bad)
			}
		}
	}
}

// Tabs and question marks trigger completion and help in the RouterOS terminal.
func TestScriptIsSafeToPaste(t *testing.T) {
	for name, s := range allScripts(t) {
		for _, r := range s {
			if r != '\n' && (r < ' ' || r > '~') || r == '?' {
				t.Errorf("%s: contains %q", name, r)
				break
			}
		}
		if !strings.HasSuffix(s, "}\n") || strings.Contains(s, "<no value>") {
			t.Errorf("%s: bad ending or missing value", name)
		}
	}
}

// topLevelBlocks splits a script where braces balance, ignoring quoted text.
func topLevelBlocks(t *testing.T, s string) []string {
	t.Helper()
	var blocks []string
	depth, start, quoted := 0, 0, false
	for i, c := range s {
		switch {
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{':
			if depth == 0 {
				start = i
			}
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				blocks = append(blocks, s[start:i+1])
			}
		case depth == 0 && c != '\n':
			t.Fatalf("command outside a block at %d: %q", i, c)
		}
	}
	if depth != 0 || quoted {
		t.Fatalf("unbalanced script: depth %d quoted %v", depth, quoted)
	}
	return blocks
}

func TestScriptChecksVersionBeforeChanges(t *testing.T) {
	for name, s := range allScripts(t) {
		blocks := topLevelBlocks(t, s)
		if len(blocks) != 2 {
			t.Fatalf("%s: %d blocks, want 2", name, len(blocks))
		}
		major := name[:1]
		check := `:if ([:pick $zyVer 0 1] != "` + major + `") do={ :error ("ZYAD: script ini untuk RouterOS v` + major + `, router ini "`
		change := regexp.MustCompile(` (remove|add|set|import) |/file print`)
		if !strings.Contains(blocks[0], check) || change.MatchString(blocks[0]) || strings.Count(blocks[0], "\n") != 3 {
			t.Errorf("%s: block 1 must only check the version:\n%s", name, blocks[0])
		}
		first := change.FindStringIndex(strings.ReplaceAll(blocks[1], ":set ", ":SET "))
		if first == nil || strings.Index(blocks[1], check) < 0 || strings.Index(blocks[1], check) > first[0] {
			t.Errorf("%s: block 2 must repeat the check before changing anything", name)
			continue
		}
		// Nothing may fail deliberately once changes have started.
		if strings.LastIndex(blocks[1], ":error") > first[0] {
			t.Errorf("%s: :error after the first change", name)
		}
	}
}

func TestScriptPreconditions(t *testing.T) {
	for _, in := range []VPNScriptInput{scriptInput(6, domain.VPNOpenVPN), scriptInput(7, domain.VPNOpenVPN), scriptInput(7, domain.VPNWireGuard)} {
		s := mustRender(t, in)
		firstRemove := strings.Index(s, " remove ")
		for _, want := range []string{
			"[:pick $zyDate 0 4]", "[:pick $zyDate 7 11]", // 2026-12-21 and dec/21/2026
			"ZYAD: jam router belum benar, aktifkan NTP lalu tempel ulang",
			`:if ($zyPort != "8728") do={ :error ("ZYAD: port API`,
		} {
			if i := strings.Index(s, want); i < 0 || i > firstRemove {
				t.Errorf("%d/%s: %q must come before the first change", in.Major, in.Protocol, want)
			}
		}
	}
}

func TestScriptV6NeverMentionsWireGuard(t *testing.T) {
	for name, s := range allScripts(t) {
		if got := strings.Contains(s, "wireguard"); got == strings.HasPrefix(name, "6") {
			t.Errorf("%s: mentions wireguard = %v", name, got)
		}
	}
}

func lineWith(t *testing.T, s, part string) string {
	t.Helper()
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, part) {
			return l
		}
	}
	t.Fatalf("no line contains %q", part)
	return ""
}

func TestScriptCiphers(t *testing.T) {
	v6 := lineWith(t, mustRender(t, scriptInput(6, domain.VPNOpenVPN)), "/interface ovpn-client add")
	if !strings.Contains(v6, "cipher=aes256 ") || strings.Contains(v6, "protocol=") {
		t.Errorf("v6: %s", v6)
	}
	v7 := lineWith(t, mustRender(t, scriptInput(7, domain.VPNOpenVPN)), "/interface ovpn-client add")
	if !strings.Contains(v7, "cipher=aes256-cbc ") || !strings.Contains(v7, "protocol=tcp ") {
		t.Errorf("v7: %s", v7)
	}
	for _, l := range []string{v6, v7} {
		for _, want := range []string{"add-default-route=no", "verify-server-certificate=yes", "comment=zyad-vpn", "disabled=no", "connect-to=vpn.example.test port=1194"} {
			if !strings.Contains(l, want) {
				t.Errorf("missing %q in %s", want, l)
			}
		}
	}
}

func TestScriptWireGuardTunnel(t *testing.T) {
	s := mustRender(t, scriptInput(7, domain.VPNWireGuard))
	for _, want := range []string{
		`private-key="` + strings.Repeat("P", 43) + `="`,
		`public-key="` + strings.Repeat("H", 43) + `=" endpoint-address=vpn.example.test endpoint-port=51820 allowed-address=198.18.64.1/32 persistent-keepalive=25s`,
		"/ip address add address=198.18.64.10/32 network=198.18.64.1 interface=zyad-vpn comment=zyad-vpn",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(s, "ovpn-client add") || strings.Contains(s, "/certificate import") {
		t.Error("wireguard script must not create an openvpn client")
	}
}

func TestScriptCAIsOneEscapedLine(t *testing.T) {
	in := scriptInput(6, domain.VPNOpenVPN)
	// openssl writes a text preamble with quotes and dollars; only the PEM block may survive.
	in.CAPEM = "Certificate:\n  \"$x\" = 1?\n" + strings.ReplaceAll(testCAPEM, "\n", "\r\n")
	l := lineWith(t, mustRender(t, in), "contents=")
	want := `contents="` + strings.ReplaceAll(testCAPEM, "\n", `\n`) + `"`
	if !strings.Contains(l, want) {
		t.Errorf("CA line = %s", l)
	}
}

// Every created object carries the comment, except groups (no comment on v6).
func TestScriptCreatedObjectsAreMarked(t *testing.T) {
	for name, s := range allScripts(t) {
		for _, l := range strings.Split(s, "\n") {
			if strings.Contains(l, " add ") && !strings.Contains(l, "/user group add") && !strings.Contains(l, "comment=zyad-vpn") {
				t.Errorf("%s: unmarked object: %s", name, l)
			}
			// Removals select by our comment or by a reserved name only.
			if strings.Contains(l, " remove ") && !strings.Contains(l, `where comment="zyad-vpn"]`) &&
				!strings.Contains(l, `name="zyad-vpn-api"]`) && !strings.Contains(l, `where name~"^zyad-vpn-ca.txt"]`) {
				t.Errorf("%s: broad removal: %s", name, l)
			}
		}
	}
}

func TestScriptRemovesOldObjectsFirst(t *testing.T) {
	common := []string{
		"/ip firewall filter remove ", "/user remove ", "/user group remove ", "/ip address remove ",
		"/interface ovpn-client remove ", "/certificate remove ", "/file remove ",
	}
	for name, s := range allScripts(t) {
		want := common
		if name[0] == '7' {
			want = append([]string{"/interface wireguard peers remove ", "/interface wireguard remove "}, common...)
		}
		firstAdd := strings.Index(s, " add ")
		if firstAdd < 0 {
			firstAdd = len(s)
		}
		for _, w := range want {
			if i := strings.Index(s, w); i < 0 || i > firstAdd {
				t.Errorf("%s: %q must run before the first add", name, w)
			}
		}
	}
}

func TestScriptAPIAccess(t *testing.T) {
	in := scriptInput(7, domain.VPNWireGuard)
	in.APIPort = 8730
	s := mustRender(t, in)
	for _, want := range []string{
		"/user group add name=zyad-vpn-api policy=api,read,write,test",
		`/user add name=zyad-vpn-api group=zyad-vpn-api address=198.18.64.1/32 password="` + strings.Repeat("ab", 16) + `" comment=zyad-vpn`,
		"/ip service set $zyApi address=198.18.64.1/32 disabled=no",
		`/ip service set $zyApi address=($zyKeep . "198.18.64.1/32")`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	rule := "/ip firewall filter add chain=input action=accept protocol=tcp dst-port=8730 src-address=198.18.64.1 in-interface=zyad-vpn comment=zyad-vpn"
	if strings.Count(s, rule) != 2 || strings.Count(s, rule+" place-before=[:pick $zyRules 0]") != 1 {
		t.Error("filter rule must exist with and without place-before")
	}
	if !strings.Contains(s, "/ip firewall filter find where dynamic=no") {
		t.Error("place-before must skip dynamic rules")
	}
	if !strings.Contains(s, `:put "ZYAD: selesai. Kembali ke zyad, status akan berubah menjadi Tersambung."`) {
		t.Error("missing final message")
	}
}

// Dropping the only allowed address would open the API service to everyone.
func TestCleanupNeverOpensAPIService(t *testing.T) {
	for _, major := range []int{6, 7} {
		s := RenderVPNCleanupScript(major)
		if l := lineWith(t, s, `address=""`); !strings.Contains(l, "disabled=yes") {
			t.Errorf("v%d: %s", major, l)
		}
		if strings.Contains(s, "disabled=no") {
			t.Errorf("v%d: cleanup must not enable anything", major)
		}
	}
	if RenderVPNCleanupScript(5) != "" {
		t.Error("unsupported version must give no script")
	}
}

func TestScriptRejectsUnsafeInput(t *testing.T) {
	fields := map[string]func(*VPNScriptInput, string){
		"Endpoint":     func(in *VPNScriptInput, v string) { in.Endpoint = v },
		"PeerName":     func(in *VPNScriptInput, v string) { in.PeerName = v },
		"Password":     func(in *VPNScriptInput, v string) { in.Password = v },
		"PrivateKey":   func(in *VPNScriptInput, v string) { in.PrivateKey = v },
		"HubPublicKey": func(in *VPNScriptInput, v string) { in.HubPublicKey = v },
		"APIUser":      func(in *VPNScriptInput, v string) { in.APIUser = v },
		"APIPassword":  func(in *VPNScriptInput, v string) { in.APIPassword = v },
		"HubIP":        func(in *VPNScriptInput, v string) { in.HubIP = v },
		"Address":      func(in *VPNScriptInput, v string) { in.Address = v },
	}
	for name, set := range fields {
		protocol := domain.VPNOpenVPN
		if strings.HasSuffix(name, "Key") {
			protocol = domain.VPNWireGuard
		}
		for _, bad := range []string{"", `a"b`, "a$b", `a\b`, "a\nb", "a\n", "a b", "a;b", "a]b", "a?b", "a{b}"} {
			in := scriptInput(7, protocol)
			set(&in, bad)
			s, err := RenderVPNScript(in)
			if err == nil || s != "" {
				t.Errorf("%s = %q must be rejected", name, bad)
				continue
			}
			if len(bad) > 1 && strings.Contains(err.Error(), bad) {
				t.Errorf("%s: error repeats the value: %v", name, err)
			}
		}
	}
	key := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")}))
	for name, mutate := range map[string]func(*VPNScriptInput){
		"v6 wireguard": func(in *VPNScriptInput) { *in = scriptInput(6, domain.VPNWireGuard) },
		"major":        func(in *VPNScriptInput) { in.Major = 5 },
		"protocol":     func(in *VPNScriptInput) { in.Protocol = "sstp" },
		"port":         func(in *VPNScriptInput) { in.Port = 0 },
		"api port":     func(in *VPNScriptInput) { in.APIPort = 70000 },
		"other hub":    func(in *VPNScriptInput) { in.HubIP = "10.0.0.1" },
		"no ca":        func(in *VPNScriptInput) { in.CAPEM = "" },
		"private key":  func(in *VPNScriptInput) { in.CAPEM = key },
		"ca and key":   func(in *VPNScriptInput) { in.CAPEM = testCAPEM + key },
		"two certs":    func(in *VPNScriptInput) { in.CAPEM = testCAPEM + testCAPEM },
		"huge ca": func(in *VPNScriptInput) {
			in.CAPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: make([]byte, 4000)}))
		},
	} {
		in := scriptInput(6, domain.VPNOpenVPN)
		mutate(&in)
		if s, err := RenderVPNScript(in); err == nil || s != "" {
			t.Errorf("%s must be rejected", name)
		}
	}
}
