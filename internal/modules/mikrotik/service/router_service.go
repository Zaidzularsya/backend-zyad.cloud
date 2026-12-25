package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"

	corecrypto "zyad.cloud/internal/core/crypto"
	"zyad.cloud/internal/modules/mikrotik"
	"zyad.cloud/internal/modules/mikrotik/domain"
	"zyad.cloud/internal/modules/mikrotik/repository"
	pmk "zyad.cloud/internal/platform/mikrotik"
)

// Check outcomes stored in last_check_status.
const (
	CheckStatusOK           = "ok"
	CheckStatusUnreachable  = "unreachable"
	CheckStatusAuthFailed   = "auth_failed"
	CheckStatusTLSUntrusted = "tls_untrusted"
	CheckStatusHostBlocked  = "host_not_allowed"
)

// CheckStatuses lists every CheckStatus* value. The last_check_status CHECK
// constraint (migrations 000168, 000170) must accept all of them; a unit test
// keeps this list in sync with the constants and an integration test stores
// each one.
var CheckStatuses = []string{
	CheckStatusOK, CheckStatusUnreachable, CheckStatusAuthFailed, CheckStatusTLSUntrusted, CheckStatusHostBlocked,
}

const maxNameLength = 100

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ClientFactory is the seam between the service and the router transport, so
// tests can inject pmk.FakeClient.
type ClientFactory interface {
	Detect(ctx context.Context, ep pmk.Endpoint) (apiType, version string, err error)
	New(apiType string, ep pmk.Endpoint) (pmk.RouterClient, error)
}

type platformFactory struct{}

func (platformFactory) Detect(ctx context.Context, ep pmk.Endpoint) (string, string, error) {
	return pmk.Detect(ctx, ep)
}

func (platformFactory) New(apiType string, ep pmk.Endpoint) (pmk.RouterClient, error) {
	return pmk.NewClient(apiType, ep)
}

// NewPlatformClientFactory returns the production ClientFactory.
func NewPlatformClientFactory() ClientFactory { return platformFactory{} }

type RegisterInput struct {
	Name           string
	Host           string
	Port           int
	Username       string
	Password       string
	UseTLS         bool
	TLSFingerprint string
	ActorUserID    string
}

// UpdateInput is a partial update: nil means unchanged. An empty Password also
// means unchanged.
type UpdateInput struct {
	Name           *string
	Host           *string
	Port           *int
	Username       *string
	Password       *string
	UseTLS         *bool
	TLSFingerprint *string
	ActorUserID    string
}

// RouterQuotaEnforcer enforces workspace router count caps (mikrotik.max_routers).
// Satisfied by *organizationservice.QuotaEnforcer.
type RouterQuotaEnforcer interface {
	RequireRoom(ctx context.Context, organizationID, featureKey string) error
}

type RouterService struct {
	repo           repository.RouterRepository
	factory        ClientFactory
	secret         string
	allowedPrivate []netip.Prefix
	validateHost   func(ctx context.Context, host string, allowed []netip.Prefix) ([]netip.Addr, bool, error)
	vpns           VPNReader           // nil until SetVPNReader
	quota          RouterQuotaEnforcer // nil until SetQuotaEnforcer
	now            func() time.Time    // injectable clock

	statsMu    sync.Mutex
	statsCache map[string]statsCacheEntry
}

func NewRouterService(repo repository.RouterRepository, factory ClientFactory, secret string, allowedPrivate []netip.Prefix) *RouterService {
	return &RouterService{
		repo:           repo,
		factory:        factory,
		secret:         secret,
		allowedPrivate: allowedPrivate,
		validateHost:   pmk.ValidateHost,
		now:            time.Now,
		statsCache:     map[string]statsCacheEntry{},
	}
}

// VPNReader reads the VPN peers of routers; satisfied by repository.VPNRepository.
type VPNReader interface {
	ByRouterIDs(ctx context.Context, scope coretenant.Scope, ids []string, now time.Time) (map[string]domain.RouterVPN, error)
}

// SetVPNReader makes every loaded router carry its VPN peer. Without a reader a
// VPN router is treated as a regular one, whose address the host policy refuses.
func (s *RouterService) SetVPNReader(r VPNReader) { s.vpns = r }

// SetQuotaEnforcer enforces mikrotik.max_routers before probing/storing a router.
func (s *RouterService) SetQuotaEnforcer(q RouterQuotaEnforcer) { s.quota = q }

// attachVPN fills VPN on routers loaded from the repository. A read error is
// returned: guessing would apply the wrong host policy.
func (s *RouterService) attachVPN(ctx context.Context, scope coretenant.Scope, routers []domain.Router) error {
	if s.vpns == nil || len(routers) == 0 {
		return nil
	}
	ids := make([]string, len(routers))
	for i, r := range routers {
		ids[i] = r.ID
	}
	vpns, err := s.vpns.ByRouterIDs(ctx, scope, ids, s.now().UTC())
	if err != nil {
		return fmt.Errorf("load router vpn: %w", err)
	}
	for i := range routers {
		routers[i].VPN = nil
		if v, ok := vpns[routers[i].ID]; ok {
			routers[i].VPN = &v
		}
	}
	return nil
}

func invalid(msg string) error { return &mikrotik.InvalidInputError{Message: msg} }

func validID(id string) bool { return uuidPattern.MatchString(id) }

// validateHostSyntax rejects anything but a bare hostname or IP literal: URLs,
// credentials, paths and host:port belong elsewhere (the Port field).
func validateHostSyntax(host string) error {
	if host == "" {
		return invalid("host is required")
	}
	if strings.ContainsAny(host, "@/?#\\ \t\r\n") {
		return invalid("host must be a bare hostname or IP address")
	}
	if strings.Contains(host, ":") {
		if _, err := netip.ParseAddr(host); err != nil {
			return invalid("host must not contain a scheme or port; use the port field")
		}
	}
	if strings.ContainsAny(host, "[]") {
		return invalid("host must be a bare hostname or IP address")
	}
	return nil
}

func validatePort(port int) error {
	if port < 0 || port > 65535 {
		return invalid("port must be between 1 and 65535")
	}
	return nil
}

func defaultPort(port int, useTLS bool) int {
	if port != 0 {
		return port
	}
	if useTLS {
		return 443
	}
	return 80
}

// allowedFor returns the private ranges a router may be dialed in. A VPN router
// gets only its own /32, so one tenant can never reach another tenant's tunnel
// address; every other router uses the operator allow list.
func (s *RouterService) allowedFor(r domain.Router) []netip.Prefix {
	if r.VPN != nil {
		return []netip.Prefix{netip.PrefixFrom(r.VPN.Address, r.VPN.Address.BitLen())}
	}
	return s.allowedPrivate
}

// checkHostPolicy resolves the host and applies the network policy: the host
// must be public or inside the allow list, and a public host requires TLS.
func (s *RouterService) checkHostPolicy(ctx context.Context, host string, useTLS bool, allowed []netip.Prefix) error {
	_, public, err := s.validateHost(ctx, host, allowed)
	if err != nil {
		if errors.Is(err, pmk.ErrHostNotAllowed) {
			return mikrotik.ErrHostNotAllowed
		}
		// Resolution failure: the router cannot be reached from here.
		return mikrotik.ErrUnreachable
	}
	if public && !useTLS {
		return mikrotik.ErrTLSRequired
	}
	return nil
}

// lockVPNEndpoint enforces that a VPN router keeps its generated endpoint. The
// form always resends these fields, so equal values are dropped (no probe) and
// different ones are rejected before anything is dialed.
func lockVPNEndpoint(current domain.Router, in UpdateInput) (UpdateInput, error) {
	const msg = "alamat router VPN diatur otomatis; buat script baru untuk mengubahnya"
	if in.Host != nil {
		if strings.TrimSpace(*in.Host) != current.Host {
			return in, invalid(msg)
		}
		in.Host = nil
	}
	if in.Port != nil {
		if *in.Port != current.Port {
			return in, invalid(msg)
		}
		in.Port = nil
	}
	if in.UseTLS != nil {
		if *in.UseTLS != current.UseTLS {
			return in, invalid(msg)
		}
		in.UseTLS = nil
	}
	if in.TLSFingerprint != nil {
		if strings.TrimSpace(*in.TLSFingerprint) != current.TLSFingerprint {
			return in, invalid(msg)
		}
		in.TLSFingerprint = nil
	}
	return in, nil
}

// scrub replaces every non-empty secret in msg with "***".
func scrub(msg string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			msg = strings.ReplaceAll(msg, secret, "***")
		}
	}
	return msg
}

// translateClientError maps platform errors to module errors. Unknown errors
// are not trusted to be free of credentials: they are logged scrubbed and
// replaced by the fixed unreachable-class error.
func translateClientError(err error, secrets ...string) error {
	var tlsErr *pmk.TLSUntrustedError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &tlsErr):
		return &mikrotik.TLSUntrustedError{Fingerprint: tlsErr.Fingerprint, PinMismatch: tlsErr.PinMismatch}
	case errors.Is(err, pmk.ErrHostNotAllowed):
		return mikrotik.ErrHostNotAllowed
	case errors.Is(err, pmk.ErrAuthFailed):
		return mikrotik.ErrAuthFailed
	case errors.Is(err, pmk.ErrUnreachable):
		return mikrotik.ErrUnreachable
	default:
		slog.Warn("mikrotik: unclassified router error", "error", scrub(err.Error(), secrets...), "type", fmt.Sprintf("%T", err))
		return mikrotik.ErrUnreachable
	}
}

// storeError keeps known repository sentinels and replaces anything else with a
// fixed message, since the raw error could echo the values we tried to store.
func storeError(err error, secrets ...string) error {
	for _, known := range []error{
		mikrotik.ErrRouterNotFound, mikrotik.ErrRouterNameTaken, mikrotik.ErrNotVPNRouter, mikrotik.ErrAlreadyVPNRouter, mikrotik.ErrVPNAddressExhausted,
	} {
		if errors.Is(err, known) {
			return err
		}
	}
	slog.Warn("mikrotik: router store failed", "error", scrub(err.Error(), secrets...), "type", fmt.Sprintf("%T", err))
	return errors.New("store router failed")
}

// audit writes an audit entry after a mutation has already been committed.
// The repository has no transaction shared with this service, so a failure here
// cannot undo the mutation; it is logged instead of failing a request that
// actually succeeded.
func (s *RouterService) audit(ctx context.Context, scope coretenant.Scope, entry repository.AuditEntry) {
	if err := s.repo.InsertAudit(ctx, scope, entry); err != nil {
		slog.Warn("mikrotik: audit insert failed", "router_id", entry.TargetID, "event", entry.Event, "error", scrub(err.Error()))
	}
}

func checkStatusFor(err error) string {
	switch {
	case err == nil:
		return CheckStatusOK
	case errors.Is(err, mikrotik.ErrTLSUntrusted):
		return CheckStatusTLSUntrusted
	case errors.Is(err, mikrotik.ErrAuthFailed):
		return CheckStatusAuthFailed
	case errors.Is(err, mikrotik.ErrHostNotAllowed):
		return CheckStatusHostBlocked
	default:
		return CheckStatusUnreachable
	}
}

func (s *RouterService) endpoint(host string, port int, useTLS bool, fingerprint, username, password string, allowed []netip.Prefix) pmk.Endpoint {
	return pmk.Endpoint{
		Host:           host,
		Port:           port,
		Username:       username,
		Password:       password,
		UseTLS:         useTLS,
		TLSFingerprint: fingerprint,
		AllowedPrivate: allowed,
	}
}

func auditMetadata(r domain.Router) map[string]any {
	return map[string]any{"name": r.Name, "host": r.Host, "port": r.Port}
}

// Register validates and probes a router, then stores it with an encrypted
// password. Nothing is persisted when the probe fails.
func (s *RouterService) Register(ctx context.Context, scope coretenant.Scope, in RegisterInput) (domain.Router, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Host = strings.TrimSpace(in.Host)
	in.Username = strings.TrimSpace(in.Username)
	in.TLSFingerprint = strings.TrimSpace(in.TLSFingerprint)
	switch {
	case in.Name == "" || len(in.Name) > maxNameLength:
		return domain.Router{}, invalid("name is required and must be at most 100 characters")
	case in.Username == "":
		return domain.Router{}, invalid("username is required")
	case in.Password == "":
		return domain.Router{}, invalid("password is required")
	}
	if err := validateHostSyntax(in.Host); err != nil {
		return domain.Router{}, err
	}
	if err := validatePort(in.Port); err != nil {
		return domain.Router{}, err
	}
	in.Port = defaultPort(in.Port, in.UseTLS)

	if s.quota != nil {
		if err := s.quota.RequireRoom(ctx, scope.OrganizationID(), domain.FeatureMikrotikMaxRouters); err != nil {
			return domain.Router{}, err
		}
	}

	if err := s.checkHostPolicy(ctx, in.Host, in.UseTLS, s.allowedPrivate); err != nil {
		return domain.Router{}, err
	}
	apiType, version, err := s.factory.Detect(ctx, s.endpoint(in.Host, in.Port, in.UseTLS, in.TLSFingerprint, in.Username, in.Password, s.allowedPrivate))
	if err != nil {
		return domain.Router{}, translateClientError(err, in.Password)
	}
	encrypted, err := corecrypto.EncryptSecret(s.secret, in.Password)
	if err != nil {
		return domain.Router{}, errors.New("encrypt router password")
	}
	router, err := s.repo.Create(ctx, scope, repository.CreateRouterParams{
		Name:              in.Name,
		Host:              in.Host,
		Port:              in.Port,
		APIType:           domain.APIType(apiType),
		UseTLS:            in.UseTLS,
		TLSFingerprint:    in.TLSFingerprint,
		Username:          in.Username,
		PasswordEncrypted: encrypted,
		RouterOSVersion:   version,
		CreatedBy:         in.ActorUserID,
	})
	if err != nil {
		return domain.Router{}, storeError(err, in.Password, encrypted)
	}
	s.audit(ctx, scope, repository.AuditEntry{
		Event: "router.created", ActorUserID: in.ActorUserID, TargetID: router.ID, Metadata: auditMetadata(router),
	})
	return router, nil
}

func (s *RouterService) Get(ctx context.Context, scope coretenant.Scope, id string) (domain.Router, error) {
	if !validID(id) {
		return domain.Router{}, mikrotik.ErrRouterNotFound
	}
	router, err := s.repo.FindByID(ctx, scope, id)
	if err != nil {
		return domain.Router{}, err
	}
	routers := []domain.Router{router}
	if err := s.attachVPN(ctx, scope, routers); err != nil {
		return domain.Router{}, err
	}
	return routers[0], nil
}

// Summary returns the database-only secret and task counts of one router.
func (s *RouterService) Summary(ctx context.Context, scope coretenant.Scope, id string) (domain.RouterSummary, error) {
	if _, err := s.Get(ctx, scope, id); err != nil {
		return domain.RouterSummary{}, err
	}
	return s.repo.Summary(ctx, scope, id)
}

func (s *RouterService) List(ctx context.Context, scope coretenant.Scope, limit, offset int) ([]domain.Router, int64, error) {
	routers, total, err := s.repo.List(ctx, scope, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	if err := s.attachVPN(ctx, scope, routers); err != nil {
		return nil, 0, err
	}
	return routers, total, nil
}

// Check probes the stored router and records the outcome. On a failed probe it
// returns the refreshed router together with the translated error, so callers
// can both report the stored status and surface details such as the TLS
// fingerprint.
func (s *RouterService) Check(ctx context.Context, scope coretenant.Scope, id string) (domain.Router, error) {
	router, err := s.Get(ctx, scope, id)
	if err != nil {
		return domain.Router{}, err
	}
	version, checkErr := s.probe(ctx, router)
	if err := s.repo.RecordCheck(ctx, scope, id, checkStatusFor(checkErr), version); err != nil {
		return domain.Router{}, err
	}
	refreshed, err := s.Get(ctx, scope, id)
	if err != nil {
		return domain.Router{}, err
	}
	return refreshed, checkErr
}

func (s *RouterService) probe(ctx context.Context, router domain.Router) (string, error) {
	client, password, err := s.dial(ctx, router)
	if err != nil {
		return "", err
	}
	version, err := client.Version(ctx)
	if err != nil {
		return "", translateClientError(err, password, router.PasswordEncrypted)
	}
	return version, nil
}

// dial decrypts the stored password, applies the host policy and builds a
// client for the stored router. The plaintext password is returned only so the
// caller (same package) can scrub it from errors and logs; it must never be
// logged, stored or returned to API clients.
func (s *RouterService) dial(ctx context.Context, router domain.Router) (pmk.RouterClient, string, error) {
	password, err := corecrypto.DecryptSecret(s.secret, router.PasswordEncrypted)
	if err != nil {
		return nil, "", errors.New("decrypt router password")
	}
	if err := s.checkHostPolicy(ctx, router.Host, router.UseTLS, s.allowedFor(router)); err != nil {
		return nil, "", err
	}
	client, err := s.factory.New(string(router.APIType), s.endpoint(router.Host, router.Port, router.UseTLS, router.TLSFingerprint, router.Username, password, s.allowedFor(router)))
	if err != nil {
		return nil, "", mikrotik.ErrUnreachable
	}
	return client, password, nil
}

// openClient loads a router by id and opens a RouterOS client for it. secrets
// lists every value that must be scrubbed from anything derived from errors.
func (s *RouterService) openClient(ctx context.Context, scope coretenant.Scope, id string) (domain.Router, pmk.RouterClient, []string, error) {
	router, err := s.Get(ctx, scope, id)
	if err != nil {
		return domain.Router{}, nil, nil, err
	}
	client, password, err := s.dial(ctx, router)
	if err != nil {
		return domain.Router{}, nil, nil, err
	}
	return router, client, []string{password, router.PasswordEncrypted}, nil
}

// Update applies a partial update. Changing the endpoint or credentials
// re-validates the host policy and re-probes the router before saving.
func (s *RouterService) Update(ctx context.Context, scope coretenant.Scope, id string, in UpdateInput) (domain.Router, error) {
	current, err := s.Get(ctx, scope, id)
	if err != nil {
		return domain.Router{}, err
	}
	if current.VPN != nil {
		if in, err = lockVPNEndpoint(current, in); err != nil {
			return domain.Router{}, err
		}
	}
	params := repository.UpdateRouterParams{UpdatedBy: in.ActorUserID}
	next := current

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || len(name) > maxNameLength {
			return domain.Router{}, invalid("name is required and must be at most 100 characters")
		}
		params.Name, next.Name = &name, name
	}
	if in.Username != nil {
		username := strings.TrimSpace(*in.Username)
		if username == "" {
			return domain.Router{}, invalid("username is required")
		}
		params.Username, next.Username = &username, username
	}
	if in.Host != nil {
		host := strings.TrimSpace(*in.Host)
		if err := validateHostSyntax(host); err != nil {
			return domain.Router{}, err
		}
		params.Host, next.Host = &host, host
	}
	if in.Port != nil {
		if err := validatePort(*in.Port); err != nil {
			return domain.Router{}, err
		}
	}
	if in.UseTLS != nil {
		params.UseTLS, next.UseTLS = in.UseTLS, *in.UseTLS
	}
	if in.TLSFingerprint != nil {
		fp := strings.TrimSpace(*in.TLSFingerprint)
		params.TLSFingerprint, next.TLSFingerprint = &fp, fp
	}
	if in.Port != nil {
		port := *in.Port
		if port == 0 {
			port = defaultPort(0, next.UseTLS)
		}
		params.Port, next.Port = &port, port
	}

	newPassword := ""
	if in.Password != nil {
		newPassword = *in.Password
	}
	connectionChanged := params.Host != nil || params.Port != nil || params.UseTLS != nil ||
		params.TLSFingerprint != nil || params.Username != nil || newPassword != ""

	if connectionChanged {
		password := newPassword
		if password == "" {
			if password, err = corecrypto.DecryptSecret(s.secret, current.PasswordEncrypted); err != nil {
				return domain.Router{}, errors.New("decrypt router password")
			}
		} else {
			encrypted, err := corecrypto.EncryptSecret(s.secret, password)
			if err != nil {
				return domain.Router{}, errors.New("encrypt router password")
			}
			params.PasswordEncrypted = &encrypted
		}
		if err := s.checkHostPolicy(ctx, next.Host, next.UseTLS, s.allowedFor(next)); err != nil {
			return domain.Router{}, err
		}
		apiType, version, err := s.factory.Detect(ctx, s.endpoint(next.Host, next.Port, next.UseTLS, next.TLSFingerprint, next.Username, password, s.allowedFor(next)))
		if err != nil {
			return domain.Router{}, translateClientError(err, password, current.PasswordEncrypted, derefStr(params.PasswordEncrypted))
		}
		at := domain.APIType(apiType)
		params.APIType, params.RouterOSVersion = &at, &version
	}

	updated, err := s.repo.Update(ctx, scope, id, params)
	if err != nil {
		return domain.Router{}, storeError(err, newPassword, s.storedPassword(current), derefStr(params.PasswordEncrypted), current.PasswordEncrypted)
	}
	updated.VPN = current.VPN // the endpoint is locked, so the peer is unchanged
	s.dropStats(scope, id)
	if connectionChanged {
		// Bookkeeping after a committed update (no shared transaction): log, do not fail.
		if err := s.repo.RecordCheck(ctx, scope, id, CheckStatusOK, updated.RouterOSVersion); err != nil {
			slog.Warn("mikrotik: record check after update failed", "router_id", id, "error", scrub(err.Error()))
		}
	}
	s.audit(ctx, scope, repository.AuditEntry{
		Event: "router.updated", ActorUserID: in.ActorUserID, TargetID: id, Metadata: auditMetadata(updated),
	})
	return updated, nil
}

// Delete soft-deletes the router; by is the acting user id.
func (s *RouterService) Delete(ctx context.Context, scope coretenant.Scope, id, by string) error {
	router, err := s.Get(ctx, scope, id)
	if err != nil {
		return err
	}
	if err := s.repo.SoftDelete(ctx, scope, id, by); err != nil {
		return err
	}
	s.dropStats(scope, id)
	s.audit(ctx, scope, repository.AuditEntry{
		Event: "router.deleted", ActorUserID: by, TargetID: id, Metadata: auditMetadata(router),
	})
	return nil
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// storedPassword decrypts the stored password only so it can be scrubbed from
// logs; failures yield an empty string.
func (s *RouterService) storedPassword(r domain.Router) string {
	plain, err := corecrypto.DecryptSecret(s.secret, r.PasswordEncrypted)
	if err != nil {
		return ""
	}
	return plain
}
