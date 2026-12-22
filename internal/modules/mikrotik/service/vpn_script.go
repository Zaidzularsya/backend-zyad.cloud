package service

import (
	"embed"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"text/template"

	"zyad.cloud/internal/modules/mikrotik/domain"
)

const (
	// Hub addresses inside the tunnels; the subnets are fixed by migration 000208.
	vpnOpenVPNHubIP   = "198.18.0.1"
	vpnWireGuardHubIP = "198.18.64.1"

	// vpnAPIUser names both the RouterOS user and its group.
	vpnAPIUser = "zyad-vpn-api"

	// maxVPNCALength: RouterOS v6 cannot hold more than 4095 bytes in a file's contents.
	maxVPNCALength = 4000
)

//go:embed vpnscript/*.rsc.tmpl
var vpnScriptFS embed.FS

var vpnScripts = template.Must(template.ParseFS(vpnScriptFS, "vpnscript/*.rsc.tmpl"))

// VPNScriptInput holds every value of an onboarding script. It carries secrets:
// never log it.
type VPNScriptInput struct {
	Major    int // RouterOS major version, 6 or 7
	Protocol domain.VPNProtocol
	Endpoint string
	Port     int
	HubIP    string
	Address  string
	PeerName string

	// OpenVPN only.
	Password string
	CAPEM    string

	// WireGuard only.
	PrivateKey   string
	HubPublicKey string

	APIUser     string
	APIPassword string
	APIPort     int
}

// Values are placed in a script without escaping, so each must match a pattern
// that contains nothing RouterOS interprets.
var (
	vpnHostPattern  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	vpnNamePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	vpnTokenPattern = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	vpnKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)
)

// validate names the bad field only; values may be secret.
func (in VPNScriptInput) validate() error {
	bad := func(field string) error { return fmt.Errorf("vpn script: invalid %s", field) }
	if in.Major != 6 && in.Major != 7 {
		return bad("RouterOS version")
	}
	hub := vpnOpenVPNHubIP
	switch in.Protocol {
	case domain.VPNOpenVPN:
		if !vpnTokenPattern.MatchString(in.Password) {
			return bad("vpn password")
		}
	case domain.VPNWireGuard:
		if in.Major != 7 {
			return bad("protocol for this RouterOS version")
		}
		if !vpnKeyPattern.MatchString(in.PrivateKey) {
			return bad("private key")
		}
		if !vpnKeyPattern.MatchString(in.HubPublicKey) {
			return bad("hub public key")
		}
		hub = vpnWireGuardHubIP
	default:
		return bad("protocol")
	}
	addr, err := netip.ParseAddr(in.Address)
	switch {
	case in.HubIP != hub:
		return bad("hub address")
	case err != nil || !addr.Is4():
		return bad("router address")
	case !vpnHostPattern.MatchString(in.Endpoint):
		return bad("endpoint")
	case in.Port < 1 || in.Port > 65535:
		return bad("endpoint port")
	case !vpnNamePattern.MatchString(in.PeerName):
		return bad("peer name")
	case !vpnNamePattern.MatchString(in.APIUser):
		return bad("api user")
	case !vpnTokenPattern.MatchString(in.APIPassword):
		return bad("api password")
	case in.APIPort < 1 || in.APIPort > 65535:
		return bad("api port")
	}
	return nil
}

// escapeVPNCA returns the CA certificate as one line for a RouterOS string. It
// is re-encoded, so text around the PEM block is dropped; anything other than
// exactly one certificate (a private key above all) is refused.
func escapeVPNCA(caPEM string) (string, error) {
	block, rest := pem.Decode([]byte(caPEM))
	if block == nil || block.Type != "CERTIFICATE" || strings.Contains(string(rest), "-----BEGIN") {
		return "", errors.New("vpn script: the openvpn CA must be exactly one PEM certificate")
	}
	clean := string(pem.EncodeToMemory(&pem.Block{Type: block.Type, Bytes: block.Bytes}))
	if len(clean) > maxVPNCALength {
		return "", errors.New("vpn script: the openvpn CA is too large for RouterOS")
	}
	return strings.ReplaceAll(clean, "\n", `\n`), nil
}

type vpnScriptData struct {
	VPNScriptInput
	CA     string
	HubIPs []string // every hub address a previous script may have allowed
}

func executeVPNScript(name string, data vpnScriptData) (string, error) {
	data.HubIPs = []string{vpnOpenVPNHubIP, vpnWireGuardHubIP}
	var out strings.Builder
	if err := vpnScripts.ExecuteTemplate(&out, name, data); err != nil {
		return "", err
	}
	return pasteableVPNScript(data.Major, out.String()), nil
}

// vpnScriptLineLength bounds a pasted line: the v6 terminal redraws the whole
// line for every character.
const vpnScriptLineLength = 150

var vpnScriptEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "\n", `\n`)

// pasteableVPNScript packs a script for a terminal: every line but the last only
// appends text to a variable, and the last one checks and runs that text.
//
// A terminal runs whatever still parses. A plain multi-line block that fails to
// parse, because of a command from another RouterOS version or a damaged paste,
// is dropped and the REST of the pasted lines run one by one, past every check.
// Here a single line never changes the router. (One large block around it all
// would do too, but v6 parses an open block again for every character: minutes.)
func pasteableVPNScript(major int, script string) string {
	script = strings.TrimRight(script, "\n") + "\n"
	var out strings.Builder
	out.WriteString(":global zyS \"\"\n")
	for _, line := range strings.SplitAfter(script, "\n") {
		for len(line) > 0 {
			n := min(len(line), vpnScriptLineLength)
			fmt.Fprintf(&out, ":set zyS ($zyS . \"%s\")\n", vpnScriptEscaper.Replace(line[:n]))
			line = line[n:]
		}
	}
	// The variable holds secrets, so it is removed before anything can fail.
	out.WriteString(`{ :local zyT $zyS; :set zyS; :local zyVer [/system resource get version]; `)
	fmt.Fprintf(&out, `:if ([:pick $zyVer 0 1] != "%d") do={ :error ("ZYAD: script ini untuk RouterOS v%d, router ini " . $zyVer . ". Pilih versi yang sesuai di zyad lalu buat script baru.") }; `, major, major)
	fmt.Fprintf(&out, `:if ([:len $zyT] != %d) do={ :error "ZYAD: script tidak tertempel utuh. Salin lalu tempel ulang." }; `, len(script))
	out.WriteString("[[:parse $zyT]] }\n")
	return out.String()
}

// RenderVPNScript returns the script a tenant pastes into the router. The
// result contains secrets.
func RenderVPNScript(in VPNScriptInput) (string, error) {
	if err := in.validate(); err != nil {
		return "", err
	}
	data := vpnScriptData{VPNScriptInput: in}
	if in.Protocol == domain.VPNWireGuard {
		return executeVPNScript("wireguard.rsc.tmpl", data)
	}
	var err error
	if data.CA, err = escapeVPNCA(in.CAPEM); err != nil {
		return "", err
	}
	return executeVPNScript("openvpn.rsc.tmpl", data)
}

// RenderVPNCleanupScript returns the script that removes everything the
// onboarding scripts created. It holds no secrets; "" for an unsupported version.
func RenderVPNCleanupScript(major int) string {
	if major != 6 && major != 7 {
		return ""
	}
	s, err := executeVPNScript("cleanup.rsc.tmpl", vpnScriptData{VPNScriptInput: VPNScriptInput{Major: major, APIUser: vpnAPIUser}})
	if err != nil {
		panic(err) // embedded template with constant input; covered by tests
	}
	return s
}
