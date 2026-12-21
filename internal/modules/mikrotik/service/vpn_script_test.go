package service

import (
	"encoding/pem"
	"regexp"
	"strconv"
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

func mustPaste(t *testing.T, in VPNScriptInput) string {
	t.Helper()
	s, err := RenderVPNScript(in)
	if err != nil {
		t.Fatalf("render %d/%s: %v", in.Major, in.Protocol, err)
	}
	return s
}

var (
	pastedAppend = regexp.MustCompile(`^:set zyS \(\$zyS \. "((?:[^"\\$]|\\["\\$n])*)"\)$`)
	pastedLast   = regexp.MustCompile(`^\{ :local zyT \$zyS; :set zyS; :local zyVer \[/system resource get version\]; ` +
		`:if \(\[:pick \$zyVer 0 1\] != "([67])"\) do=\{ :error \("ZYAD: script ini untuk RouterOS v([67]), router ini " \. \$zyVer \. "[^"$\\]*"\) \}; ` +
		`:if \(\[:len \$zyT\] != ([0-9]+)\) do=\{ :error "ZYAD: [^"$\\]*" \}; \[\[:parse \$zyT\]\] \}$`)
)

// unpack returns the script the router runs, and fails unless every pasted line
// is one of the known harmless forms.
func unpack(t *testing.T, pasted string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(pasted, "\n"), "\n")
	last := len(lines) - 1
	if lines[0] != `:global zyS ""` || !strings.HasSuffix(pasted, "\n") {
		t.Fatalf("bad start or end: %q", lines[0])
	}
	var out strings.Builder
	for _, l := range lines[1:last] {
		m := pastedAppend.FindStringSubmatch(l)
		if m == nil {
			t.Fatalf("this line does more than collect text: %s", l)
		}
		out.WriteString(strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`, `\n`, "\n").Replace(m[1]))
	}
	m := pastedLast.FindStringSubmatch(lines[last])
	if m == nil {
		t.Fatalf("last line: %s", lines[last])
	}
	if m[3] != strconv.Itoa(out.Len()) {
		t.Fatalf("length check says %s, script has %d", m[3], out.Len())
	}
	return out.String()
}

func mustRender(t *testing.T, in VPNScriptInput) string {
	t.Helper()
	return unpack(t, mustPaste(t, in))
}

// pastedScripts returns every script a tenant can receive.
func pastedScripts(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"6/openvpn":   mustPaste(t, scriptInput(6, domain.VPNOpenVPN)),
		"7/openvpn":   mustPaste(t, scriptInput(7, domain.VPNOpenVPN)),
		"7/wireguard": mustPaste(t, scriptInput(7, domain.VPNWireGuard)),
		"6/cleanup":   RenderVPNCleanupScript(6),
		"7/cleanup":   RenderVPNCleanupScript(7),
	}
}

// allScripts returns the same scripts the way the router runs them.
func allScripts(t *testing.T) map[string]string {
	t.Helper()
	out := pastedScripts(t)
	for name, s := range out {
		out[name] = unpack(t, s)
	}
	return out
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

// A terminal runs every pasted line that parses, also after an earlier one
// failed. unpack proves that no line but the last can change anything, and that
// the last one checks version and length first. Tabs and question marks trigger
// completion and help.
func TestPastedScriptRunsWhollyOrNotAtAll(t *testing.T) {
	for name, s := range pastedScripts(t) {
		if m := pastedLast.FindStringSubmatch(lineWith(t, s, "[:parse $zyT]")); m == nil || m[1] != name[:1] || m[2] != name[:1] {
			t.Errorf("%s: wrong version check", name)
		}
		body := unpack(t, s)
		if strings.Contains(body, "<no value>") || strings.Contains(body, "\n\n") {
			t.Errorf("%s: missing value or blank line", name)
		}
		for _, r := range s {
			if r != '\n' && (r < ' ' || r > '~') || r == '?' {
				t.Errorf("%s: contains %q", name, r)
				break
			}
		}
	}
}

func TestPasteableScriptRoundTrip(t *testing.T) {
	want := `:put "a\n$b" ` + strings.Repeat(`\"$`, 200) + "\nx\n"
	if got := unpack(t, pasteableVPNScript(7, want+"\n")); got != want {
		t.Errorf("got %q", got)
	}
}

// Nothing may fail deliberately once changes have started.
func TestScriptChecksBeforeChanges(t *testing.T) {
	change := regexp.MustCompile(`(?m)^ *(:do \{ )?/[a-z -]+ (remove|add|set|import) |/file print`)
	for name, s := range allScripts(t) {
		first := change.FindStringIndex(s)
		if first == nil || strings.LastIndex(s, ":error") > first[0] {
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
			`:if ([:len [/interface find where name="zyad-vpn"]] > [:len [/interface find where name="zyad-vpn" comment="zyad-vpn"]]) do={ :error "ZYAD: `,
			`:if ([:len [/user find where name="zyad-vpn-api"]] > [:len [/user find where name="zyad-vpn-api" comment="zyad-vpn"]]) do={ :error "ZYAD: `,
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
		`/user group set [find where name="zyad-vpn-api"] policy=api,read,write,test`,
		`/user add name=zyad-vpn-api group=zyad-vpn-api address=198.18.64.1/32 password="` + strings.Repeat("ab", 16) + `" comment=zyad-vpn`,
		`[[:parse ("/ip service set " . $zyApi . " disabled=no " . $zyKey . "=198.18.64.1/32")]]`,
		`[[:parse ("/ip service set " . $zyApi . " " . $zyKey . "=" . $zyKeep . "198.18.64.1/32")]]`,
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

// Newer v7 renamed the address property of /ip service; the old name draws a
// warning and will go away.
func TestScriptUsesTheServicePropertyOfTheRouter(t *testing.T) {
	for name, s := range allScripts(t) {
		if strings.Contains(s, "/ip service set $zyApi") || strings.Contains(s, "$zyApi address") ||
			!strings.Contains(s, `:local zyKey "address"`) || !strings.Contains(s, `:set zyKey "available-from"`) {
			t.Errorf("%s: the property name must come from zyKey", name)
		}
	}
}

// Dropping the only allowed address would open the API service to everyone.
func TestCleanupNeverOpensAPIService(t *testing.T) {
	for _, major := range []int{6, 7} {
		s := unpack(t, RenderVPNCleanupScript(major))
		if l := lineWith(t, s, `$zyKey . "=\"\""`); !strings.Contains(l, "disabled=yes") {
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
